from __future__ import annotations

import time
from typing import Any

from bson import ObjectId
from bson.errors import InvalidId
from pymongo import ASCENDING
from pymongo.errors import DuplicateKeyError

TOP_JOB_LISTS_COLLECTION = "top-job-lists"
DEFAULT_TOP_JOBS_LIMIT = 100
TOP_JOBS_LIMIT_ENV = "TOP_JOBS_LIMIT"


def resolve_top_jobs_limit(raw_value: Any = None) -> int:
    if raw_value is None or str(raw_value).strip() == "":
        return DEFAULT_TOP_JOBS_LIMIT
    try:
        value = int(str(raw_value).strip())
    except (TypeError, ValueError) as exc:
        raise ValueError("TOP_JOBS_LIMIT must be a positive integer") from exc
    if value <= 0:
        raise ValueError("TOP_JOBS_LIMIT must be a positive integer")
    return value


def _object_id(value: Any) -> ObjectId | None:
    if isinstance(value, ObjectId):
        return value
    if not isinstance(value, str):
        return None
    try:
        return ObjectId(value)
    except (InvalidId, TypeError):
        return None


def _updated_at_seconds(job_doc: dict) -> int:
    updated_at = job_doc.get("updated_at")
    if isinstance(updated_at, dict):
        try:
            return int(updated_at.get("seconds") or 0)
        except (TypeError, ValueError):
            return 0
    return 0


def score_preferences_met_count(score_doc: dict) -> int:
    preferences = score_doc.get("preference_scores")
    if not isinstance(preferences, list):
        return 0
    count = 0
    for entry in preferences:
        if not isinstance(entry, dict):
            continue
        if entry.get("score_available") is False:
            continue
        count += 1
    return count


def _eligible_scores(score_docs: list[dict], identity_id: str) -> list[dict]:
    eligible = []
    for score_doc in score_docs:
        if str(score_doc.get("identity_id") or "") != identity_id:
            continue
        if score_doc.get("scoring_status") != "scored":
            continue
        if score_doc.get("weighted_score_available") is not True:
            continue
        job_id = str(score_doc.get("job_id") or "")
        if not job_id:
            continue
        eligible.append(score_doc)
    return eligible


def _load_jobs_by_id(job_descriptions_col, score_docs: list[dict]) -> dict[str, dict]:
    object_ids = []
    seen = set()
    for score_doc in score_docs:
        job_id = str(score_doc.get("job_id") or "")
        if not job_id or job_id in seen:
            continue
        obj_id = _object_id(job_id)
        if obj_id is None:
            continue
        seen.add(job_id)
        object_ids.append(obj_id)
    if not object_ids:
        return {}
    jobs = {}
    for job_doc in job_descriptions_col.find({"_id": {"$in": object_ids}}):
        job_id = str(job_doc.get("_id") or job_doc.get("id") or "")
        if job_id:
            jobs[job_id] = job_doc
    return jobs


def build_ordered_top_job_ids(score_docs: list[dict], jobs_by_id: dict[str, dict], limit: int) -> list[str]:
    entries = []
    for score_doc in score_docs:
        job_id = str(score_doc.get("job_id") or "")
        job_doc = jobs_by_id.get(job_id)
        if not job_doc:
            continue
        if job_doc.get("is_open") is False:
            continue
        try:
            weighted_score = float(score_doc.get("weighted_score") or 0)
        except (TypeError, ValueError):
            weighted_score = 0.0
        entries.append(
            {
                "job_id": job_id,
                "weighted_score": weighted_score,
                "preferences_met": score_preferences_met_count(score_doc),
                "updated_at": _updated_at_seconds(job_doc),
            }
        )

    # Match the API default score-desc sort:
    # weighted_score desc, prefs-met count desc, updated_at desc, job id desc.
    entries.sort(key=lambda entry: entry["job_id"], reverse=True)
    entries.sort(
        key=lambda entry: (
            -entry["weighted_score"],
            -entry["preferences_met"],
            -entry["updated_at"],
        )
    )
    return [entry["job_id"] for entry in entries[: max(0, int(limit))]]


def _update_applied(result: Any) -> bool:
    if result is None:
        return True
    if getattr(result, "upserted_id", None) is not None:
        return True
    return bool(getattr(result, "matched_count", 0))


def rebuild_top_job_list(
    top_job_lists_col,
    job_descriptions_col,
    job_preference_scores_col,
    identity_id: str,
    limit: int = DEFAULT_TOP_JOBS_LIMIT,
    max_attempts: int = 5,
) -> list[str]:
    identity_id = str(identity_id or "")
    if not identity_id:
        return []
    limit = resolve_top_jobs_limit(limit)
    for attempt in range(max_attempts):
        existing = top_job_lists_col.find_one({"identity_id": identity_id}) or {}
        version = int(existing.get("version") or 0) if isinstance(existing, dict) else 0

        score_docs = list(job_preference_scores_col.find({"identity_id": identity_id}))
        eligible = _eligible_scores(score_docs, identity_id)
        jobs_by_id = _load_jobs_by_id(job_descriptions_col, eligible)
        job_ids = build_ordered_top_job_ids(eligible, jobs_by_id, limit)

        filter_doc: dict[str, Any] = {"identity_id": identity_id, "version": version}
        if version == 0:
            filter_doc = {
                "identity_id": identity_id,
                "$or": [{"version": 0}, {"version": {"$exists": False}}],
            }
        update_doc = {
            "$set": {
                "identity_id": identity_id,
                "job_ids": job_ids,
                "version": version + 1,
                "updated_at": {"seconds": int(time.time()), "nanos": 0},
            }
        }
        try:
            result = top_job_lists_col.update_one(filter_doc, update_doc, upsert=True)
        except DuplicateKeyError:
            if attempt == max_attempts - 1:
                raise
            continue
        if _update_applied(result):
            return job_ids
    return []


def get_top_job_lists_collection(job_preference_scores_col):
    database = getattr(job_preference_scores_col, "database", None)
    if database is None:
        return None
    return database[TOP_JOB_LISTS_COLLECTION]


def ensure_top_job_list_indexes(top_job_lists_col) -> None:
    if not hasattr(top_job_lists_col, "create_index"):
        return
    try:
        top_job_lists_col.create_index(
            [("identity_id", ASCENDING)],
            unique=True,
            name="uq_top_job_list_identity",
        )
    except Exception:
        # Legacy/duplicate data must not prevent scoring; rebuild still uses CAS.
        pass


def remove_job_from_top_lists(top_job_lists_col, job_id: str) -> None:
    job_id = str(job_id or "")
    if not job_id:
        return
    if hasattr(top_job_lists_col, "update_many"):
        top_job_lists_col.update_many(
            {"job_ids": job_id},
            {"$pull": {"job_ids": job_id}, "$inc": {"version": 1}},
        )
        return
    for doc in top_job_lists_col.find({"job_ids": job_id}):
        ids = [existing for existing in (doc.get("job_ids") or []) if existing != job_id]
        version = int(doc.get("version") or 0)
        top_job_lists_col.update_one(
            {"_id": doc.get("_id"), "version": version},
            {"$set": {"job_ids": ids, "version": version + 1}},
        )


def remove_job_from_all_user_top_lists(mongo_client, job_id: str, log=None) -> int:
    updated = 0
    try:
        database_names = list(mongo_client.list_database_names())
    except Exception as exc:
        if log:
            log(f"warn: Failed to list databases for top-list cleanup: {exc}")
        return 0
    for db_name in database_names:
        if not db_name.startswith("cover_letter_") or db_name == "cover_letter_global":
            continue
        try:
            remove_job_from_top_lists(
                mongo_client[db_name][TOP_JOB_LISTS_COLLECTION],
                job_id,
            )
            updated += 1
        except Exception as exc:
            if log:
                log(f"warn: Failed to remove job {job_id} from {db_name} top lists: {exc}")
    return updated


def rebuild_all_top_job_lists(
    mongo_client,
    limit: int = DEFAULT_TOP_JOBS_LIMIT,
    global_db_name: str = "cover_letter_global",
) -> dict[str, int]:
    limit = resolve_top_jobs_limit(limit)
    global_db = mongo_client[global_db_name]
    job_descriptions_col = global_db["job-descriptions"]
    summary = {"databases": 0, "identities": 0, "lists": 0}
    for db_name in sorted(mongo_client.list_database_names()):
        if not db_name.startswith("cover_letter_") or db_name == global_db_name:
            continue
        user_db = mongo_client[db_name]
        score_col = user_db["job-preference-scores"]
        top_col = user_db[TOP_JOB_LISTS_COLLECTION]
        ensure_top_job_list_indexes(top_col)
        identity_ids = [str(value) for value in score_col.distinct("identity_id") if value]
        summary["databases"] += 1
        for identity_id in identity_ids:
            rebuild_top_job_list(
                top_col,
                job_descriptions_col,
                score_col,
                identity_id,
                limit=limit,
            )
            summary["identities"] += 1
            summary["lists"] += 1
        try:
            stale_filter = {"identity_id": {"$nin": identity_ids}}
            if hasattr(top_col, "delete_many"):
                top_col.delete_many(stale_filter)
        except Exception:
            pass
    return summary
