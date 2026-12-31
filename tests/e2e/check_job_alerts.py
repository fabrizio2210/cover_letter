"""Containerized E2E checks for job alerts.

Subcommands:
  seed           seed a verified-ready user, identity, company, job, score
  create         verify the 409 guard, verify the email, create the alert
  prepare-new    add a new matching job and make the alert due
  verify-new     inspect the digest email, snapshot, and retirement queue
  prepare-retire close one tracked job, delete another, make the alert due
  verify-retire  inspect the retired-jobs digest and final snapshot
"""

import hashlib
import json
import os
import sys
import time
import urllib.error
import urllib.request

import redis
from bson.objectid import ObjectId
from pymongo import MongoClient

MONGO_URI = os.environ.get("MONGO_HOST", "mongodb://mongo:27017/")
API_HOST = os.environ.get("API_HOST", "http://api:8080")
REDIS_HOST = os.environ.get("REDIS_HOST", "redis")
REDIS_PORT = int(os.environ.get("REDIS_PORT", "6379"))
GLOBAL_DB_NAME = os.environ.get("DB_NAME", "cover_letter")
USERNAME = "e2e-test-user@example.com"
PASSWORD = "testpassword"
EMAIL = "alerts-e2e@example.com"

JOB_A_ID = ObjectId("0000000000000000000000a1")
JOB_B_ID = ObjectId("0000000000000000000000b2")
JOB_A_TITLE = "Platform Engineer"
JOB_B_TITLE = "Backend Engineer"

_h = hashlib.sha256(USERNAME.encode()).digest()
USER_ID = _h[:16].hex()
USER_DB_NAME = f"{GLOBAL_DB_NAME}_{USER_ID}"

ALERT_FILTER = {
    "search": "Engineer",
    "score_threshold": 3,
    "min_preferences_met": 1,
    "remote_only": True,
    "hide_closed": True,
}


def wait_for_mongo():
    end = time.time() + 30
    while time.time() < end:
        try:
            client = MongoClient(MONGO_URI, serverSelectionTimeoutMS=2000)
            client.server_info()
            return client
        except Exception:
            time.sleep(0.5)
    raise SystemExit("MongoDB not reachable")


def timestamp(seconds):
    return {"seconds": int(seconds), "nanos": 0}


def job_doc(job_id, title, company_id, score):
    now = timestamp(time.time() - 3600)
    return {
        "_id": job_id,
        "company": company_id,
        "title": title,
        "description": f"{title} building reliable platforms for remote teams",
        "location": "Remote - Europe",
        "platform": "lever",
        "external_job_id": str(job_id),
        "source_url": f"https://example.com/jobs/{str(job_id)}",
        "is_open": True,
        "created_at": now,
        "updated_at": now,
    }


def score_doc(job_id, identity_id, score):
    return {
        "job_id": str(job_id),
        "identity_id": identity_id,
        "scoring_status": "scored",
        "weighted_score": score,
        "weighted_score_available": True,
        "preference_scores": [
            {
                "preference_key": "remote",
                "preference_guidance": "Remote",
                "preference_weight": 2.0,
                "score": 5,
                "score_available": True,
            }
        ],
    }


def get_ids(user_db, global_db):
    identity = user_db["identities"].find_one({"identity": "alerts-e2e"})
    company = global_db["companies"].find_one({"name": "Alerts E2E Corp"})
    if not identity or not company:
        raise SystemExit("seeded identity/company missing")
    return str(identity["_id"]), str(company["_id"])


def api_call(method, path, token=None, payload=None):
    data = json.dumps(payload).encode("utf-8") if payload is not None else None
    req = urllib.request.Request(API_HOST + path, method=method, data=data)
    req.add_header("Content-Type", "application/json")
    if token:
        req.add_header("Authorization", f"Bearer {token}")
    try:
        with urllib.request.urlopen(req, timeout=10) as resp:
            body = resp.read()
            return resp.status, json.loads(body) if body else {}
    except urllib.error.HTTPError as exc:
        body = exc.read()
        try:
            parsed = json.loads(body) if body else {}
        except Exception:
            parsed = {"raw": body.decode("utf-8", errors="replace")}
        return exc.code, parsed


def login():
    deadline = time.time() + 60
    last_error = None
    while time.time() < deadline:
        try:
            status, body = api_call("POST", "/api/login", payload={"email": USERNAME, "password": PASSWORD})
            if status == 200 and body.get("token"):
                return body["token"]
            last_error = (status, body)
        except Exception as exc:
            last_error = exc
        time.sleep(0.5)
    raise SystemExit(f"login failed: {last_error}")


def make_alert_due(user_db):
    result = user_db["job_alerts"].update_many(
        {},
        {"$set": {"next_run_at": timestamp(time.time() - 60)}},
    )
    if result.matched_count == 0:
        raise SystemExit("no alert found to make due")


def command_seed():
    client = wait_for_mongo()
    global_db = client[GLOBAL_DB_NAME]
    user_db = client[USER_DB_NAME]
    for name in ("job-descriptions", "companies"):
        global_db.drop_collection(name)
    for name in ("identities", "job-preference-scores", "user_settings", "job_alerts", "job_alert_snapshots"):
        user_db.drop_collection(name)

    company_id = global_db["companies"].insert_one(
        {"name": "Alerts E2E Corp", "description": "Company for job alerts E2E"}
    ).inserted_id
    identity_id = user_db["identities"].insert_one(
        {
            "identity": "alerts-e2e",
            "name": "Alerts E2E Identity",
            "description": "Identity for job alerts E2E",
            "roles": ["backend", "remote"],
            "preferences": [
                {"key": "remote", "guidance": "Remote", "weight": 2.0, "enabled": True}
            ],
        }
    ).inserted_id
    identity_id_str = str(identity_id)

    global_db["job-descriptions"].insert_one(job_doc(JOB_A_ID, JOB_A_TITLE, company_id, 4.2))
    user_db["job-preference-scores"].insert_one(score_doc(JOB_A_ID, identity_id_str, 4.2))
    user_db["user_settings"].insert_one(
        {
            "_id": "default",
            "email": EMAIL,
            "email_verified": False,
            "created_at": timestamp(time.time() - 3600),
            "updated_at": timestamp(time.time() - 3600),
        }
    )
    print(f"SEEDED identity_id={identity_id_str} company_id={company_id} user_db={USER_DB_NAME}")


def command_create():
    client = wait_for_mongo()
    global_db = client[GLOBAL_DB_NAME]
    user_db = client[USER_DB_NAME]
    identity_id, company_id = get_ids(user_db, global_db)
    token = login()
    payload = {
        "name": "Alerts E2E Engineer Jobs",
        "cadence": "daily",
        "filter": {
            **ALERT_FILTER,
            "identity_id": identity_id,
            "company_id": company_id,
        },
    }

    status, body = api_call("POST", "/api/job-alerts", token=token, payload=payload)
    if status != 409:
        raise SystemExit(f"expected 409 for unverified email, got {status} {body}")
    if "verify" not in body.get("error", "").lower():
        raise SystemExit(f"unexpected unverified error: {body}")

    user_db["user_settings"].update_one(
        {"_id": "default"},
        {"$set": {"email_verified": True, "email_verified_at": timestamp(time.time())}},
    )
    status, created = api_call("POST", "/api/job-alerts", token=token, payload=payload)
    if status != 201:
        raise SystemExit(f"expected 201 creating alert, got {status} {created}")
    if created.get("tracked_job_count") != 1:
        raise SystemExit(f"expected seeded snapshot count 1, got {created}")
    if created.get("enabled") is not True or created.get("cadence") != "daily":
        raise SystemExit(f"unexpected created alert: {created}")
    alert = user_db["job_alerts"].find_one({})
    if not alert:
        raise SystemExit("created alert missing in Mongo")
    snapshot = user_db["job_alert_snapshots"].find_one({"alert_id": alert["_id"]})
    if not snapshot or len(snapshot.get("tracked_jobs", [])) != 1:
        raise SystemExit(f"unexpected initial snapshot: {snapshot}")
    if snapshot["tracked_jobs"][0].get("job_id") != str(JOB_A_ID):
        raise SystemExit(f"unexpected tracked job: {snapshot['tracked_jobs'][0]}")
    print(f"CREATED alert_id={alert['_id']} next_run_at={created.get('next_run_at')}")


def command_prepare_new():
    client = wait_for_mongo()
    global_db = client[GLOBAL_DB_NAME]
    user_db = client[USER_DB_NAME]
    identity_id, company_id = get_ids(user_db, global_db)
    global_db["job-descriptions"].insert_one(job_doc(JOB_B_ID, JOB_B_TITLE, company_id, 4.8))
    user_db["job-preference-scores"].insert_one(score_doc(JOB_B_ID, identity_id, 4.8))
    make_alert_due(user_db)
    print("PREPARED new job and due alert")


def fetch_emails(redis_client):
    raw = redis_client.lrange("emails_to_send", 0, -1)
    return [json.loads(item) for item in raw]


def command_verify_new():
    client = wait_for_mongo()
    user_db = client[USER_DB_NAME]
    redis_client = redis.Redis(host=REDIS_HOST, port=REDIS_PORT, decode_responses=True)
    emails = fetch_emails(redis_client)
    if len(emails) != 1:
        raise SystemExit(f"expected exactly one digest email, got {len(emails)}")
    email = emails[0]
    if email.get("type") != "job_notification" or email.get("to") != EMAIL:
        raise SystemExit(f"unexpected envelope: {email}")
    if "1 new" not in email.get("subject", ""):
        raise SystemExit(f"unexpected subject: {email.get('subject')}")
    if JOB_B_TITLE not in email.get("html", "") or JOB_B_TITLE not in email.get("text", ""):
        raise SystemExit("new job title missing from digest")
    if JOB_A_TITLE in email.get("html", ""):
        raise SystemExit("previously tracked job must not appear as new")
    if "/dashboard/job-discovery" not in email.get("html", ""):
        raise SystemExit("discovery link missing from digest")

    alert = user_db["job_alerts"].find_one({})
    if not alert or alert.get("tracked_job_count") != 2:
        raise SystemExit(f"expected tracked count 2, got {alert}")
    if not alert.get("last_notified_at") or not alert.get("last_checked_at"):
        raise SystemExit(f"expected checked/notified timestamps, got {alert}")
    snapshot = user_db["job_alert_snapshots"].find_one({"alert_id": alert["_id"]})
    tracked_ids = {item["job_id"] for item in snapshot.get("tracked_jobs", [])}
    if tracked_ids != {str(JOB_A_ID), str(JOB_B_ID)}:
        raise SystemExit(f"unexpected snapshot job IDs: {tracked_ids}")

    raw_events = redis_client.lrange("enrichment_retiring_jobs_queue", 0, -1)
    events = [json.loads(item) for item in raw_events]
    event_job_ids = [event.get("job_id") for event in events]
    if set(event_job_ids) != {str(JOB_A_ID), str(JOB_B_ID)} or len(event_job_ids) != 2:
        raise SystemExit(f"unexpected retirement checks: {events}")
    if any(event.get("user_id") != USER_ID for event in events):
        raise SystemExit(f"retirement check has wrong user_id: {events}")

    redis_client.delete("emails_to_send", "enrichment_retiring_jobs_queue")
    print("NEW DIGEST VERIFIED")


def command_prepare_retire():
    client = wait_for_mongo()
    global_db = client[GLOBAL_DB_NAME]
    user_db = client[USER_DB_NAME]
    global_db["job-descriptions"].update_one({"_id": JOB_B_ID}, {"$set": {"is_open": False}})
    global_db["job-descriptions"].delete_one({"_id": JOB_A_ID})
    make_alert_due(user_db)
    print("PREPARED closed/deleted jobs and due alert")


def command_verify_no_email():
    redis_client = redis.Redis(host=REDIS_HOST, port=REDIS_PORT, decode_responses=True)
    emails = fetch_emails(redis_client)
    if emails:
        raise SystemExit(f"expected no duplicate digest email, got {emails}")


def command_verify_retire():
    client = wait_for_mongo()
    user_db = client[USER_DB_NAME]
    redis_client = redis.Redis(host=REDIS_HOST, port=REDIS_PORT, decode_responses=True)
    emails = fetch_emails(redis_client)
    if len(emails) != 1:
        raise SystemExit(f"expected exactly one retired digest email, got {len(emails)}")
    email = emails[0]
    if "2 retired" not in email.get("subject", ""):
        raise SystemExit(f"unexpected retired subject: {email.get('subject')}")
    for title in (JOB_A_TITLE, JOB_B_TITLE):
        if title not in email.get("html", "") or title not in email.get("text", ""):
            raise SystemExit(f"retired title {title!r} missing from digest")
    if "no longer available" not in email.get("html", ""):
        raise SystemExit("retired marker missing from digest")

    alert = user_db["job_alerts"].find_one({})
    if not alert or alert.get("tracked_job_count") != 0:
        raise SystemExit(f"expected tracked count 0 (hide_closed=true), got {alert}")
    snapshot = user_db["job_alert_snapshots"].find_one({"alert_id": alert["_id"]})
    if snapshot.get("tracked_jobs"):
        raise SystemExit(f"expected empty final snapshot, got {snapshot}")

    redis_client.delete("emails_to_send", "enrichment_retiring_jobs_queue")
    print("RETIRED DIGEST VERIFIED")


COMMANDS = {
    "seed": command_seed,
    "create": command_create,
    "prepare-new": command_prepare_new,
    "verify-new": command_verify_new,
    "prepare-retire": command_prepare_retire,
    "verify-retire": command_verify_retire,
    "verify-no-email": command_verify_no_email,
}


def main():
    if len(sys.argv) != 2 or sys.argv[1] not in COMMANDS:
        raise SystemExit(f"usage: {sys.argv[0]} {{{'|'.join(COMMANDS)}}}")
    COMMANDS[sys.argv[1]]()


if __name__ == "__main__":
    main()
