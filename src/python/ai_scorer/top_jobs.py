from __future__ import annotations

import time
from typing import Any

from bson import ObjectId
from bson.errors import InvalidId
from pymongo import ASCENDING
from pymongo.errors import DuplicateKeyError

TOP_JOB_LISTS_COLLECTION = "top-job-lists"
TOP_JOB_LIST_SCHEMA_VERSION = 2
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


def _normalize_value(value: Any) -> Any:
    if isinstance(value, ObjectId):
        return str(value)
    if isinstance(value, dict):
        return {key: _normalize_value(item) for key, item in value.items()}
    if isinstance(value, (list, tuple)):
        return [_normalize_value(item) for item in value]
    return value


def normalize_score_snapshot(score_doc: dict | None) -> dict:
    if not isinstance(score_doc, dict):
        return {}
    score = _normalize_value(score_doc)
    if "_id" in score:
        score["id"] = str(score.pop("_id"))
    score["job_id"] = str(score.get("job_id") or "")
    score["identity_id"] = str(score.get("identity_id") or "")
    preferences = score.get("preference_scores")
    if not isinstance(preferences, list):
        score["preference_scores"] = []
    return score


def normalize_company_snapshot(company_doc: dict | None) -> dict | None:
    if not isinstance(company_doc, dict):
        return None
    company = _normalize_value(company_doc)
    if "_id" in company:
        company["id"] = str(company.pop("_id"))
    if "field_id" not in company and "field" in company:
        company["field_id"] = company["field"]
    if "fieldInfo" in company:
        field_info = company.pop("fieldInfo")
        if isinstance(field_info, dict) and "_id" in field_info:
            field_info["id"] = str(field_info.pop("_id"))
        company["field_info"] = field_info
    return company


def _company_reference_from_job(job_doc: dict | None) -> str:
    if not isinstance(job_doc, dict):
        return ""
    ref = job_doc.get("company")
    if ref is None:
        ref = job_doc.get("company_id")
    if ref is None:
        return ""
    return str(ref)


def normalize_job_snapshot(job_doc: dict | None, company_doc: dict | None = None) -> dict:
    if not isinstance(job_doc, dict):
        return {}
    job = _normalize_value(
        {
            key: value
            for key, value in job_doc.items()
            if key not in {"_id", "company", "company_id", "companyInfo", "company_info"}
        }
    )
    job_id = job_doc.get("_id") if job_doc.get("_id") is not None else job_doc.get("id")
    job["id"] = str(job_id or "")
    company_ref = _company_reference_from_job(job_doc)
    if company_ref:
        job["company_id"] = company_ref
    company_info = normalize_company_snapshot(company_doc)
    if company_info is not None:
        job["company_info"] = company_info
    return job


def _updated_at_seconds(job_doc: dict | None) -> int:
    if not isinstance(job_doc, dict):
        return 0
    updated_at = job_doc.get("updated_at")
    if isinstance(updated_at, dict):
        try:
            return int(updated_at.get("seconds") or 0)
        except (TypeError, ValueError):
            return 0
    return 0


def score_preferences_met_count(score_doc: dict | None) -> int:
    if not isinstance(score_doc, dict):
        return 0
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


def _weighted_score(score_doc: dict | None) -> float:
    if not isinstance(score_doc, dict):
        return 0.0
    try:
        return float(score_doc.get("weighted_score") or 0)
    except (TypeError, ValueError):
        return 0.0


def _eligible_scores(score_docs: list[dict], identity_id: str) -> list[dict]:
    eligible = []
    for score_doc in score_docs:
        if not isinstance(score_doc, dict):
            continue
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


def _score_doc_is_eligible(score_doc: dict | None) -> bool:
    if not isinstance(score_doc, dict):
        return False
    if score_doc.get("scoring_status") != "scored":
        return False
    return score_doc.get("weighted_score_available") is True


def _job_doc_is_open(job_doc: dict | None) -> bool:
    if not isinstance(job_doc, dict):
        return False
    return job_doc.get("is_open") is not False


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


def _load_job_by_id(job_descriptions_col, job_id: str) -> dict | None:
    obj_id = _object_id(job_id)
    if obj_id is None:
        return None
    for job_doc in job_descriptions_col.find({"_id": {"$in": [obj_id]}}):
        found_id = str(job_doc.get("_id") or job_doc.get("id") or "")
        if found_id == job_id:
            return job_doc
    return None


def _load_companies_by_id(companies_col, company_ids: list[str]) -> dict[str, dict]:
    if companies_col is None or not company_ids:
        return {}
    object_ids = []
    seen = set()
    for company_id in company_ids:
        if not company_id or company_id in seen:
            continue
        obj_id = _object_id(company_id)
        if obj_id is None:
            continue
        seen.add(company_id)
        object_ids.append(obj_id)
    if not object_ids:
        return {}
    companies = {}
    for company_doc in companies_col.find({"_id": {"$in": object_ids}}):
        company_id = str(company_doc.get("_id") or company_doc.get("id") or "")
        if company_id:
            companies[company_id] = company_doc
    return companies


def _load_company_for_job(companies_col, job_doc: dict | None) -> dict | None:
    company_id = _company_reference_from_job(job_doc)
    if not company_id:
        return None
    companies = _load_companies_by_id(companies_col, [company_id])
    return companies.get(company_id)


def _ranked_candidates(
    score_docs: list[dict],
    jobs_by_id: dict[str, dict],
    limit: int,
) -> list[tuple[dict, dict]]:
    candidates = []
    for score_doc in score_docs:
        job_id = str(score_doc.get("job_id") or "")
        job_doc = jobs_by_id.get(job_id)
        if not job_doc or not _job_doc_is_open(job_doc):
            continue
        candidates.append(
            {
                "job_id": job_id,
                "score_doc": score_doc,
                "job_doc": job_doc,
                "weighted_score": _weighted_score(score_doc),
                "preferences_met": score_preferences_met_count(score_doc),
                "updated_at": _updated_at_seconds(job_doc),
            }
        )

    # Match the API default score-desc sort:
    # weighted_score desc, prefs-met count desc, updated_at desc, job id desc.
    candidates.sort(key=lambda entry: entry["job_id"], reverse=True)
    candidates.sort(
        key=lambda entry: (
            -entry["weighted_score"],
            -entry["preferences_met"],
            -entry["updated_at"],
        )
    )
    return [
        (entry["score_doc"], entry["job_doc"])
        for entry in candidates[: max(0, int(limit))]
    ]


def build_ordered_top_job_ids(score_docs: list[dict], jobs_by_id: dict[str, dict], limit: int) -> list[str]:
    return [
        str(score_doc.get("job_id") or "")
        for score_doc, _ in _ranked_candidates(score_docs, jobs_by_id, limit)
    ]


def _entry_rank_fields(entry: dict) -> tuple[float, int, int, str]:
    score = entry.get("score") if isinstance(entry, dict) else None
    job = entry.get("job") if isinstance(entry, dict) else None
    job_id = str(entry.get("job_id") or "") if isinstance(entry, dict) else ""
    return (
        _weighted_score(score),
        score_preferences_met_count(score),
        _updated_at_seconds(job),
        job_id,
    )


def _sort_top_entries(entries: list[dict]) -> list[dict]:
    sorted_entries = [entry for entry in entries if isinstance(entry, dict)]
    sorted_entries.sort(key=lambda entry: str(entry.get("job_id") or ""), reverse=True)
    sorted_entries.sort(
        key=lambda entry: (
            -_weighted_score(entry.get("score")),
            -score_preferences_met_count(entry.get("score")),
            -_updated_at_seconds(entry.get("job")),
        )
    )
    return sorted_entries


def _build_top_entry(score_doc: dict, job_doc: dict, company_doc: dict | None) -> dict:
    return {
        "job_id": str(job_doc.get("_id") or job_doc.get("id") or score_doc.get("job_id") or ""),
        "score": normalize_score_snapshot(score_doc),
        "job": normalize_job_snapshot(job_doc, company_doc),
    }


def _build_top_entries(
    score_docs: list[dict],
    jobs_by_id: dict[str, dict],
    companies_col,
    limit: int,
) -> list[dict]:
    ranked = _ranked_candidates(score_docs, jobs_by_id, limit)
    company_ids = [
        _company_reference_from_job(job_doc)
        for _, job_doc in ranked
    ]
    companies_by_id = _load_companies_by_id(companies_col, company_ids)
    entries = []
    for score_doc, job_doc in ranked:
        company_id = _company_reference_from_job(job_doc)
        entries.append(
            _build_top_entry(score_doc, job_doc, companies_by_id.get(company_id))
        )
    return entries


def _update_applied(result: Any) -> bool:
    if result is None:
        return True
    if getattr(result, "upserted_id", None) is not None:
        return True
    return bool(getattr(result, "matched_count", 0))


def _version_filter(identity_id: str, version: int) -> dict[str, Any]:
    if version == 0:
        return {
            "identity_id": identity_id,
            "$or": [{"version": 0}, {"version": {"$exists": False}}],
        }
    return {"identity_id": identity_id, "version": version}


def rebuild_top_job_list(
    top_job_lists_col,
    job_descriptions_col,
    job_preference_scores_col,
    identity_id: str,
    limit: int = DEFAULT_TOP_JOBS_LIMIT,
    companies_col=None,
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
        entries = _build_top_entries(eligible, jobs_by_id, companies_col, limit)

        filter_doc = _version_filter(identity_id, version)
        update_doc = {
            "$set": {
                "identity_id": identity_id,
                "entries": entries,
                "schema_version": TOP_JOB_LIST_SCHEMA_VERSION,
                "version": version + 1,
                "updated_at": {"seconds": int(time.time()), "nanos": 0},
            },
            "$unset": {"job_ids": ""},
        }
        try:
            result = top_job_lists_col.update_one(filter_doc, update_doc, upsert=True)
        except DuplicateKeyError:
            if attempt == max_attempts - 1:
                raise
            continue
        if _update_applied(result):
            return [entry["job_id"] for entry in entries]
    return []


def apply_scoring_to_top_job_list(
    top_job_lists_col,
    job_descriptions_col,
    companies_col,
    job_preference_scores_col,
    identity_id: str,
    job_id: str,
    limit: int = DEFAULT_TOP_JOBS_LIMIT,
    max_attempts: int = 5,
) -> list[str]:
    """Incrementally apply one job's latest score state to the top list.

    Full rebuild is only used when the list document is missing/legacy or empty
    and the incoming job is eligible.
    """
    identity_id = str(identity_id or "")
    job_id = str(job_id or "")
    if not identity_id or not job_id:
        return []
    limit = resolve_top_jobs_limit(limit)

    score_doc = job_preference_scores_col.find_one(
        {"job_id": job_id, "identity_id": identity_id}
    )
    job_doc = _load_job_by_id(job_descriptions_col, job_id)
    eligible = _score_doc_is_eligible(score_doc) and _job_doc_is_open(job_doc)
    new_entry = None
    if eligible:
        company_doc = _load_company_for_job(companies_col, job_doc)
        new_entry = _build_top_entry(score_doc, job_doc, company_doc)

    existing = top_job_lists_col.find_one({"identity_id": identity_id})
    if existing is None or not isinstance(existing.get("entries"), list):
        return rebuild_top_job_list(
            top_job_lists_col,
            job_descriptions_col,
            job_preference_scores_col,
            identity_id,
            limit=limit,
            companies_col=companies_col,
        )
    if len(existing.get("entries") or []) == 0 and new_entry is not None:
        return rebuild_top_job_list(
            top_job_lists_col,
            job_descriptions_col,
            job_preference_scores_col,
            identity_id,
            limit=limit,
            companies_col=companies_col,
        )

    for attempt in range(max_attempts):
        if attempt > 0:
            existing = top_job_lists_col.find_one({"identity_id": identity_id})
            if existing is None or not isinstance(existing.get("entries"), list):
                return rebuild_top_job_list(
                    top_job_lists_col,
                    job_descriptions_col,
                    job_preference_scores_col,
                    identity_id,
                    limit=limit,
                    companies_col=companies_col,
                )
            if len(existing.get("entries") or []) == 0 and new_entry is not None:
                return rebuild_top_job_list(
                    top_job_lists_col,
                    job_descriptions_col,
                    job_preference_scores_col,
                    identity_id,
                    limit=limit,
                    companies_col=companies_col,
                )
        existing = existing or {}
        version = int(existing.get("version") or 0) if isinstance(existing, dict) else 0
        current_entries = existing.get("entries") if isinstance(existing.get("entries"), list) else []

        next_entries = [
            entry
            for entry in current_entries
            if isinstance(entry, dict) and str(entry.get("job_id") or "") != job_id
        ]
        if new_entry is not None:
            next_entries.append(new_entry)
            next_entries = _sort_top_entries(next_entries)[:limit]
        else:
            next_entries = _sort_top_entries(next_entries)

        if next_entries == current_entries:
            return [
                str(entry.get("job_id") or "")
                for entry in current_entries
                if isinstance(entry, dict)
            ]

        update_doc = {
            "$set": {
                "identity_id": identity_id,
                "entries": next_entries,
                "schema_version": TOP_JOB_LIST_SCHEMA_VERSION,
                "version": version + 1,
                "updated_at": {"seconds": int(time.time()), "nanos": 0},
            },
            "$unset": {"job_ids": ""},
        }
        try:
            result = top_job_lists_col.update_one(
                _version_filter(identity_id, version),
                update_doc,
                upsert=True,
            )
        except DuplicateKeyError:
            if attempt == max_attempts - 1:
                raise
            existing = {}
            continue
        if _update_applied(result):
            return [str(entry.get("job_id") or "") for entry in next_entries]
        existing = {}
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
            {"$or": [{"entries.job_id": job_id}, {"job_ids": job_id}]},
            {
                "$pull": {
                    "entries": {"job_id": job_id},
                    "job_ids": job_id,
                },
                "$inc": {"version": 1},
            },
        )
        return
    for doc in top_job_lists_col.find({}):
        entries = doc.get("entries") if isinstance(doc.get("entries"), list) else []
        legacy_ids = doc.get("job_ids") if isinstance(doc.get("job_ids"), list) else []
        if not any(isinstance(entry, dict) and entry.get("job_id") == job_id for entry in entries) and job_id not in legacy_ids:
            continue
        new_entries = [
            entry
            for entry in entries
            if not (isinstance(entry, dict) and entry.get("job_id") == job_id)
        ]
        new_legacy_ids = [existing for existing in legacy_ids if existing != job_id]
        version = int(doc.get("version") or 0)
        update = {"$set": {"entries": new_entries, "version": version + 1}}
        if "job_ids" in doc:
            update["$set"]["job_ids"] = new_legacy_ids
        top_job_lists_col.update_one(
            {"identity_id": doc.get("identity_id"), "version": version},
            update,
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
    companies_col = global_db["companies"]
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
                companies_col=companies_col,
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
