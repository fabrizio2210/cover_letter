import copy
import json
import os
import queue
import threading
import time
from datetime import datetime, timezone
from typing import Any

import httpx
import redis
from bson.objectid import ObjectId
from google.protobuf.json_format import MessageToDict
from google.protobuf.timestamp_pb2 import Timestamp
from pymongo import ASCENDING, MongoClient

from src.python.common import common_pb2
from src.python.common.observability import (
    counter,
    gauge,
    histogram,
    make_redis_queue_collector,
    start_metrics_server,
)
from .decision_api.parsing import parse_decisions_response, validate_na_threshold
from .decision_api.providers import (
    DEFAULT_DECISIONS_PATH,
    DEFAULT_GEMINI_BASE_URL,
    DEFAULT_GEMINI_DECISION_MODEL,
    GeminiDecisionsProvider,
)
from .decision_api.types import (
    FULL_DOCUMENT_BASIS,
    JobBatch,
    PreferenceCase,
)
from .description_normalization import normalize_description_markdown
from .gemini_budget import (
    GeminiBudgetExceeded,
    GeminiBudgetGuard,
    resolve_gemini_daily_request_limit,
    resolve_gemini_daily_token_limit,
)
from .top_jobs import (
    DEFAULT_TOP_JOBS_LIMIT,
    TOP_JOB_LISTS_COLLECTION,
    TOP_JOBS_LIMIT_ENV,
    apply_scoring_to_top_job_list,
    ensure_top_job_list_indexes,
    get_top_job_lists_collection,
    resolve_top_jobs_limit,
)


_SCORING_STATUS_BSON: dict[int, str] = {
    common_pb2.SCORING_STATUS_UNSCORED: "unscored",
    common_pb2.SCORING_STATUS_QUEUED: "queued",
    common_pb2.SCORING_STATUS_SCORED: "scored",
    common_pb2.SCORING_STATUS_FAILED: "failed",
    common_pb2.SCORING_STATUS_SKIPPED: "skipped",
}

TERMINAL_PROGRESS_STATUSES = {"completed", "failed"}

DEFAULT_GEMINI_DECISION_TIMEOUT_SECONDS = 60.0
DEFAULT_GEMINI_DECISION_MAX_RETRIES = 3
DEFAULT_AI_SCORER_NA_THRESHOLD = 0.5
DEFAULT_AI_SCORER_MAX_PREFERENCES = 20
DEFAULT_AI_SCORER_MAX_GUIDANCE_CHARS = 500
MAX_QUESTIONS_PER_REQUEST = 1000
MAX_PREFERENCES_PER_REQUEST = 500

scorerJobs = counter("coverletter_scorer_jobs_total", "Scoring jobs processed by outcome.")
scorerDuration = histogram("coverletter_scorer_job_duration_seconds", "Scoring job duration in seconds.")
scorerLastSuccess = gauge("coverletter_scorer_last_success_timestamp_seconds", "Unix timestamp of the last successfully scored job.")
scorerLastFailure = gauge("coverletter_scorer_last_failure_timestamp_seconds", "Unix timestamp of the last failed scoring job.")
scorerActiveGauge = gauge("coverletter_scorer_active_jobs", "Scoring jobs currently being processed.")
scorerInvalidMessages = counter("coverletter_scorer_invalid_messages_total", "Scoring queue messages rejected as invalid.")
geminiRequests = counter("coverletter_gemini_requests_total", "Gemini Decisions API requests by outcome.")
geminiDuration = histogram("coverletter_gemini_request_duration_seconds", "Gemini Decisions API request duration in seconds.")
geminiTokens = counter("coverletter_gemini_tokens_total", "Gemini Decisions token usage by kind.")


def record_scorer_job(outcome: str, started: float) -> None:
    try:
        scorerJobs.inc({"outcome": outcome})
        scorerDuration.observe(max(0.0, time.perf_counter() - started), {"outcome": outcome})
        now_ts = time.time()
        if outcome == "scored":
            scorerLastSuccess.set({}, now_ts)
        elif outcome == "failed":
            scorerLastFailure.set({}, now_ts)
    except Exception:
        pass


def scoring_status_to_bson(status: int) -> str:
    return _SCORING_STATUS_BSON.get(status, "unscored")


def to_string_id(value):
    if value is None:
        return ""
    if isinstance(value, ObjectId):
        return str(value)
    return str(value)


def get_field(obj, field_name, default_value: Any = ""):
    if isinstance(obj, dict):
        return obj.get(field_name, default_value)
    return getattr(obj, field_name, default_value)


def set_field(obj, field_name, value):
    if isinstance(obj, dict):
        obj[field_name] = value
        return
    setattr(obj, field_name, value)


def get_message_id(value):
    if isinstance(value, dict):
        return to_string_id(value.get("_id") if value.get("_id") is not None else value.get("id"))
    return to_string_id(getattr(value, "id", ""))


def timestamp_dict_from_proto(ts: Timestamp):
    return {"seconds": int(ts.seconds), "nanos": int(ts.nanos)}


def now_proto_timestamp():
    ts = Timestamp()
    ts.GetCurrentTime()
    return ts


def job_proto_from_doc(job_doc):
    job_proto = common_pb2.Job(
        id=to_string_id(job_doc.get("_id")),
        company_id=to_string_id(job_doc.get("company_id") if job_doc.get("company_id") is not None else job_doc.get("company")),
        title=str(job_doc.get("title", "")),
        description=str(job_doc.get("description", "")),
        location=str(job_doc.get("location", "")),
        platform=str(job_doc.get("platform", "")),
    )
    return job_proto


def company_proto_from_doc(company_doc):
    company_proto = common_pb2.Company(
        id=to_string_id(company_doc.get("_id")),
        name=str(company_doc.get("name", "")),
        description=str(company_doc.get("description", "")),
    )
    return company_proto


def identity_proto_from_doc(identity_doc, max_guidance_chars=None):
    identity_proto = common_pb2.Identity(
        id=to_string_id(identity_doc.get("_id")),
        identity=str(identity_doc.get("identity", "")),
        name=str(identity_doc.get("name", "")),
        description=str(identity_doc.get("description", "")),
    )

    for preference in identity_doc.get("preferences", []):
        if not isinstance(preference, dict):
            continue
        guidance = str(preference.get("guidance", "") or preference.get("label", ""))
        if max_guidance_chars is not None and max_guidance_chars > 0:
            guidance = guidance[:max_guidance_chars]
        identity_proto.preferences.append(
            common_pb2.IdentityPreference(
                key=str(preference.get("key", "")),
                guidance=guidance,
                weight=float(preference.get("weight", 0) or 0),
                enabled=bool(preference.get("enabled", False)),
            )
        )

    return identity_proto


def now_timestamp_dict():
    now = datetime.now(timezone.utc)
    return {"seconds": int(now.timestamp()), "nanos": 0}


def estimate_identity_scoring_backlog(job_descriptions_col, job_preference_scores_col, identity_doc):
    identity_id = get_message_id(identity_doc)
    if not identity_id:
        return 0

    pending = 0
    jobs_cursor = job_descriptions_col.find({}, {"_id": 1, "is_open": 1})

    for job_doc in jobs_cursor:
        if job_doc.get("is_open") is False:
            continue
        job_id = to_string_id(job_doc.get("_id"))
        if not job_id:
            continue
        score_doc = job_preference_scores_col.find_one({"job_id": job_id, "identity_id": identity_id})
        if not score_doc:
            pending += 1
            continue

        status = str(score_doc.get("scoring_status", "") or "")
        if status in {"", "unscored", "queued"}:
            pending += 1

    return pending


def progress_percent(completed: int, estimated_total: int, status: str) -> int:
    if estimated_total <= 0:
        return 0
    if status in TERMINAL_PROGRESS_STATUSES:
        return 100
    return max(0, min(100, int((completed * 100) / estimated_total)))


def publish_scoring_progress(redis_client, channel_name, state, status: str, message: str = "", reason: str = ""):
    updated_at = now_proto_timestamp()
    started_at = state.started_at if getattr(state, "started_at", None) else None

    progress = common_pb2.ScoringProgress(
        run_id=str(getattr(state, "run_id", "")),
        identity_id=str(getattr(state, "identity_id", "")),
        user_id=str(getattr(state, "user_id", "") or ""),
        status=status,
        message=message,
        estimated_total=int(getattr(state, "estimated_total", 0)),
        completed=int(getattr(state, "completed", 0)),
        percent=progress_percent(int(getattr(state, "completed", 0)), int(getattr(state, "estimated_total", 0)), status),
        updated_at=updated_at,
        reason=reason,
    )

    if started_at:
        progress.started_at.CopyFrom(started_at)
    if status in TERMINAL_PROGRESS_STATUSES:
        progress.finished_at.CopyFrom(updated_at)

    payload = MessageToDict(progress, preserving_proto_field_name=True)
    if started_at:
        payload["started_at"] = timestamp_dict_from_proto(started_at)
    if progress.updated_at:
        payload["updated_at"] = timestamp_dict_from_proto(progress.updated_at)
    if status in TERMINAL_PROGRESS_STATUSES and progress.finished_at:
        payload["finished_at"] = timestamp_dict_from_proto(progress.finished_at)

    redis_client.publish(channel_name, json.dumps(payload, ensure_ascii=False))


def snapshot_scoring_state(state, user_id=""):
    if state is None:
        return None
    snapshot = common_pb2.ScoringProgress(
        run_id=str(getattr(state, "run_id", "")),
        identity_id=str(getattr(state, "identity_id", "")),
        user_id=str(user_id or getattr(state, "user_id", "") or ""),
        estimated_total=int(getattr(state, "estimated_total", 0)),
        completed=int(getattr(state, "completed", 0)),
        percent=progress_percent(
            int(getattr(state, "completed", 0)),
            int(getattr(state, "estimated_total", 0)),
            "running",
        ),
    )
    started_at = getattr(state, "started_at", None)
    if started_at:
        snapshot.started_at.CopyFrom(started_at)
    return snapshot


class ScoringRunManager:
    def __init__(self, job_descriptions_col, job_preference_scores_col, user_id=""):
        self._job_descriptions_col = job_descriptions_col
        self._job_preference_scores_col = job_preference_scores_col
        self._user_id = str(user_id or "")
        self._scoring_runs: dict[str, common_pb2.ScoringProgress] = {}
        self._start_event_published: set[str] = set()
        self._lock = threading.Lock()

    def start_or_reuse(self, identity_doc):
        with self._lock:
            state = start_or_reuse_scoring_run(
                identity_doc,
                self._job_descriptions_col,
                self._job_preference_scores_col,
                self._scoring_runs,
            )
            if state is None:
                return None, False

            identity_id = str(getattr(state, "identity_id", ""))
            should_publish_start = identity_id not in self._start_event_published
            if should_publish_start:
                self._start_event_published.add(identity_id)

            return snapshot_scoring_state(state, self._user_id), should_publish_start

    def advance(self, identity_doc):
        identity_id = get_message_id(identity_doc)
        if not identity_id:
            return None, False

        with self._lock:
            state = self._scoring_runs.get(identity_id)
            if state is None:
                return None, False

            state, completed_run = advance_scoring_run(
                state,
                identity_doc,
                self._job_descriptions_col,
                self._job_preference_scores_col,
                self._scoring_runs,
            )
            if completed_run:
                self._start_event_published.discard(identity_id)
            return snapshot_scoring_state(state, self._user_id), completed_run


def start_or_reuse_scoring_run(identity_doc, job_descriptions_col, job_preference_scores_col, scoring_runs):
    identity_id = get_message_id(identity_doc)
    if not identity_id:
        return None

    state = scoring_runs.get(identity_id)
    if state is None:
        estimated_total = max(
            1,
            estimate_identity_scoring_backlog(
                job_descriptions_col,
                job_preference_scores_col,
                identity_doc,
            ),
        )
        state = common_pb2.ScoringProgress(
            run_id=str(ObjectId()),
            identity_id=identity_id,
            estimated_total=estimated_total,
            completed=0,
            percent=0,
        )
        state.started_at.CopyFrom(now_proto_timestamp())
        scoring_runs[identity_id] = state
        return state

    refreshed_total = state.completed + estimate_identity_scoring_backlog(
        job_descriptions_col,
        job_preference_scores_col,
        identity_doc,
    )
    state.estimated_total = max(int(state.estimated_total or 1), int(refreshed_total), 1)
    return state


def advance_scoring_run(
    state,
    identity_doc,
    job_descriptions_col,
    job_preference_scores_col,
    scoring_runs,
):
    if state is None:
        return state, False

    state.completed = int(state.completed) + 1
    pending = estimate_identity_scoring_backlog(
        job_descriptions_col,
        job_preference_scores_col,
        identity_doc,
    )
    state.estimated_total = max(int(state.estimated_total or 1), int(state.completed + pending), 1)

    if pending <= 0:
        state.completed = int(state.estimated_total)
        scoring_runs.pop(str(state.identity_id), None)
        return state, True

    return state, False


def parse_object_id(value):
    if value is None:
        return None
    if isinstance(value, ObjectId):
        return value
    if isinstance(value, str):
        try:
            return ObjectId(value)
        except Exception:
            return None
    return None


def stable_test_score(job_id, preference_key):
    # Deterministic integer score in [0..5] for test mode.
    seed_text = f"{job_id}:{preference_key}"
    seed = sum(ord(ch) for ch in seed_text)
    return seed % 6


def safe_json_dump(value):
    try:
        return json.dumps(value, ensure_ascii=False, default=str)
    except Exception:
        return repr(value)


def resolve_na_threshold(raw_value=None) -> float:
    raw = str(raw_value if raw_value is not None else "").strip()
    if not raw:
        return validate_na_threshold(DEFAULT_AI_SCORER_NA_THRESHOLD)
    try:
        value = float(raw)
    except (TypeError, ValueError) as exc:
        raise ValueError(f"AI_SCORER_NA_THRESHOLD must be a float in [0, 1]: {raw!r}") from exc
    return validate_na_threshold(value)


def resolve_timeout_seconds(raw_value=None) -> float:
    raw = str(raw_value if raw_value is not None else "").strip()
    if not raw:
        return DEFAULT_GEMINI_DECISION_TIMEOUT_SECONDS
    try:
        value = float(raw)
    except (TypeError, ValueError) as exc:
        raise ValueError(
            f"GEMINI_DECISION_TIMEOUT_SECONDS must be a positive number: {raw!r}"
        ) from exc
    if not (value > 0) or value != value or value == float("inf"):
        raise ValueError(
            f"GEMINI_DECISION_TIMEOUT_SECONDS must be a positive number: {raw!r}"
        )
    return value


def resolve_max_retries(raw_value=None) -> int:
    raw = str(raw_value if raw_value is not None else "").strip()
    if not raw:
        return DEFAULT_GEMINI_DECISION_MAX_RETRIES
    try:
        value = int(raw)
    except (TypeError, ValueError) as exc:
        raise ValueError(
            f"GEMINI_DECISION_MAX_RETRIES must be a non-negative integer: {raw!r}"
        ) from exc
    if value < 0:
        raise ValueError(
            f"GEMINI_DECISION_MAX_RETRIES must be a non-negative integer: {raw!r}"
        )
    return value


def resolve_max_description_chars(raw_value=None):
    raw = str(raw_value if raw_value is not None else "").strip()
    if not raw:
        return None
    try:
        value = int(raw)
    except (TypeError, ValueError) as exc:
        raise ValueError(
            f"AI_SCORER_MAX_DESCRIPTION_CHARS must be a positive integer: {raw!r}"
        ) from exc
    if value <= 0:
        raise ValueError(
            f"AI_SCORER_MAX_DESCRIPTION_CHARS must be a positive integer: {raw!r}"
        )
    return value


def resolve_max_preferences(raw_value=None):
    if raw_value is None:
        return DEFAULT_AI_SCORER_MAX_PREFERENCES
    raw = str(raw_value).strip()
    if not raw:
        return DEFAULT_AI_SCORER_MAX_PREFERENCES
    try:
        value = int(raw)
    except (TypeError, ValueError) as exc:
        raise ValueError(
            f"AI_SCORER_MAX_PREFERENCES must be a positive integer: {raw!r}"
        ) from exc
    if value <= 0:
        raise ValueError(
            f"AI_SCORER_MAX_PREFERENCES must be a positive integer: {raw!r}"
        )
    return value


def resolve_max_guidance_chars(raw_value=None):
    if raw_value is None:
        return DEFAULT_AI_SCORER_MAX_GUIDANCE_CHARS
    raw = str(raw_value).strip()
    if not raw:
        return DEFAULT_AI_SCORER_MAX_GUIDANCE_CHARS
    try:
        value = int(raw)
    except (TypeError, ValueError) as exc:
        raise ValueError(
            f"AI_SCORER_MAX_GUIDANCE_CHARS must be a positive integer: {raw!r}"
        ) from exc
    if value <= 0:
        raise ValueError(
            f"AI_SCORER_MAX_GUIDANCE_CHARS must be a positive integer: {raw!r}"
        )
    return value


def resolve_gemini_token(environ=None) -> str:
    env = os.environ if environ is None else environ
    return (env.get("GEMINI_TOKEN", "") or env.get("GEMINI_API_KEY", "")).strip()


def build_decision_provider(config: dict[str, Any], client=None) -> GeminiDecisionsProvider:
    return GeminiDecisionsProvider(
        config.get("model") or DEFAULT_GEMINI_DECISION_MODEL,
        base_url=config.get("base_url") or DEFAULT_GEMINI_BASE_URL,
        decisions_path=config.get("decisions_path") or DEFAULT_DECISIONS_PATH,
        api_key=config.get("api_key") or "",
        timeout=float(config.get("timeout") or DEFAULT_GEMINI_DECISION_TIMEOUT_SECONDS),
        max_retries=int(config.get("max_retries") or 0),
        client=client,
        before_request=config.get("before_request"),
        on_usage=config.get("on_usage"),
    )


def _preference_guidance(preference, max_guidance_chars=None) -> str:
    guidance = str(
        get_field(preference, "guidance", "")
        or get_field(preference, "label", "")
    )
    if max_guidance_chars is not None and max_guidance_chars > 0:
        guidance = guidance[:max_guidance_chars]
    return guidance


def _preference_key(preference) -> str:
    return str(get_field(preference, "key", "") or "")


def score_preferences_batch(
    decision_provider,
    job_doc,
    preferences,
    *,
    job_id: str,
    test_mode: bool,
    na_threshold: float = DEFAULT_AI_SCORER_NA_THRESHOLD,
    max_description_chars=None,
    max_preferences=None,
    max_guidance_chars=None,
) -> list[dict[str, Any]]:
    if not preferences:
        return []
    if max_preferences is not None and max_preferences > 0:
        preferences = list(preferences)[:max_preferences]

    if test_mode:
        return [
            {
                "score": stable_test_score(job_id, _preference_key(preference)),
                "score_available": True,
            }
            for preference in preferences
        ]

    if decision_provider is None:
        raise RuntimeError("Gemini Decisions provider is required outside test mode")

    title = str(get_field(job_doc, "title", "") or "")
    location = str(get_field(job_doc, "location", "") or "")
    description = normalize_description_markdown(
        str(get_field(job_doc, "description", "") or "")
    )
    if max_description_chars is not None and max_description_chars > 0:
        description = description[:max_description_chars]

    effective_threshold = validate_na_threshold(na_threshold)
    max_preferences = min(
        MAX_PREFERENCES_PER_REQUEST,
        MAX_QUESTIONS_PER_REQUEST // 2,
    )
    results: list[dict[str, Any]] = []

    for chunk_start in range(0, len(preferences), max_preferences):
        chunk = preferences[chunk_start : chunk_start + max_preferences]
        cases: list[PreferenceCase] = []
        case_ids: list[str] = []
        for local_index, preference in enumerate(chunk):
            case_id = f"chunk{chunk_start}-pref{local_index}"
            case_ids.append(case_id)
            cases.append(
                PreferenceCase(
                    case_id=case_id,
                    job_fingerprint="",
                    fingerprint_basis="",
                    title=title,
                    location=location,
                    description=description,
                    relevant_snippets=[],
                    rendered_user_prompt="",
                    preference_key=_preference_key(preference),
                    preference_guidance=_preference_guidance(preference, max_guidance_chars),
                    expected_score=None,
                    expected_score_available=None,
                    input_basis=FULL_DOCUMENT_BASIS,
                )
            )
        batch = JobBatch(
            job_fingerprint="",
            fingerprint_basis="",
            title=title,
            location=location,
            description=description,
            input_basis=FULL_DOCUMENT_BASIS,
            preferences=cases,
        )
        gemini_started = time.perf_counter()
        try:
            response = decision_provider.score_batch(batch)
        except Exception:
            geminiRequests.inc({"outcome": "error"})
            geminiDuration.observe(time.perf_counter() - gemini_started, {"outcome": "error"})
            raise
        geminiRequests.inc({"outcome": "success"})
        geminiDuration.observe(time.perf_counter() - gemini_started, {"outcome": "success"})
        usage = getattr(response, "usage", None)
        if usage is not None:
            for kind, attr in (("input", "input_tokens"), ("output", "output_tokens"), ("total", "total_tokens")):
                value = getattr(usage, attr, None)
                if value:
                    geminiTokens.inc({"kind": kind}, float(value))
        parsed = parse_decisions_response(
            response.payload,
            response.question_map,
            na_threshold=effective_threshold,
        )
        for case_id in case_ids:
            prediction = parsed.get(case_id)
            if prediction is None or not prediction.valid:
                reason = (
                    prediction.invalid_reason
                    if prediction is not None
                    else "missing_prediction"
                )
                raise ValueError(
                    f"Invalid Decisions API response for preference batch item "
                    f"{case_id}: {reason}"
                )
            if prediction.score_available:
                results.append(
                    {
                        "score": int(prediction.score),
                        "score_available": True,
                    }
                )
            else:
                results.append({"score": 0, "score_available": False})

    return results


def upsert_identity_score_doc(
    job_preference_scores_col,
    job_id_str,
    identity_id_str,
    *,
    status,
    preference_scores=None,
    weighted_score=0.0,
    weighted_score_available=False,
):
    score_proto = common_pb2.JobPreferenceScore(
        job_id=job_id_str,
        identity_id=identity_id_str,
        scoring_status=status,
        weighted_score=float(weighted_score),
        weighted_score_available=bool(weighted_score_available),
    )

    for pref_score in preference_scores or []:
        score_proto.preference_scores.append(
            common_pb2.PreferenceScore(
                preference_key=str(pref_score.get("preference_key", "")),
                preference_guidance=str(pref_score.get("preference_guidance", "")),
                preference_weight=float(pref_score.get("preference_weight", 0) or 0),
                score=int(pref_score.get("score", 0) or 0),
                score_available=bool(pref_score.get("score_available", True)),
            )
        )

    score_doc = MessageToDict(score_proto, preserving_proto_field_name=True)
    score_doc.pop("id", None)
    score_doc["job_id"] = job_id_str
    score_doc["identity_id"] = identity_id_str
    score_doc["scoring_status"] = scoring_status_to_bson(status)
    score_doc["weighted_score"] = float(weighted_score)
    score_doc["weighted_score_available"] = bool(weighted_score_available)
    score_doc["preference_scores"] = preference_scores or []

    job_preference_scores_col.update_one(
        {"job_id": job_id_str, "identity_id": identity_id_str},
        {"$set": score_doc},
        upsert=True,
    )


def resolve_scoring_context(job_descriptions_col, companies_col, identities_col, job_id, identity_id=None):
    job_object_id = parse_object_id(job_id)
    if not job_object_id:
        return None, "invalid_job_id"

    job_doc = job_descriptions_col.find_one({"_id": job_object_id})
    if not job_doc:
        return None, "job_not_found"

    company_ref = job_doc.get("company")
    if company_ref is None:
        company_ref = job_doc.get("company_id")
    company_object_id = parse_object_id(company_ref)
    company_doc = None
    if company_object_id:
        company_doc = companies_col.find_one({"_id": company_object_id})
    elif isinstance(company_ref, str):
        company_doc = companies_col.find_one({"_id": company_ref})

    if not company_doc:
        return (job_doc, None, None, None), "company_not_found"

    if not identity_id:
        return (job_doc, company_doc, None, None), "identity_not_found"
    identity_object_id = parse_object_id(identity_id)
    identity_doc = None
    if identity_object_id:
        identity_doc = identities_col.find_one({"_id": identity_object_id})
    if not identity_doc:
        return (job_doc, company_doc, None, None), "identity_not_found"

    preferences = identity_doc.get("preferences", [])
    enabled_preferences = [pref for pref in preferences if isinstance(pref, dict) and pref.get("enabled", False)]
    if not enabled_preferences:
        return (job_doc, company_doc, identity_doc, []), "no_enabled_preferences"

    return (job_doc, company_doc, identity_doc, enabled_preferences), None


def build_preference_score_doc(preference, score_result, max_guidance_chars=None):
    preference_key = get_field(preference, "key", "")
    scored_at = now_proto_timestamp()
    score_value = int(score_result.get("score", 0) or 0)
    score_available = bool(score_result.get("score_available", True))
    guidance = _preference_guidance(preference, max_guidance_chars)

    preference_score = common_pb2.PreferenceScore(
        preference_key=preference_key,
        preference_guidance=guidance,
        preference_weight=float(get_field(preference, "weight", 0) or 0),
        score=score_value,
        scored_at=scored_at,
        score_available=score_available,
    )

    score_doc = MessageToDict(preference_score, preserving_proto_field_name=True)
    score_doc["preference_key"] = preference_key
    score_doc["preference_guidance"] = guidance
    score_doc["preference_weight"] = float(get_field(preference, "weight", 0) or 0)
    score_doc["score"] = score_value
    score_doc["score_available"] = score_available
    score_doc["scored_at"] = timestamp_dict_from_proto(scored_at)
    return score_doc


def persist_identity_scores(job_preference_scores_col, job_doc, identity_doc, preference_scores):
    job_id_str = get_message_id(job_doc)
    identity_id_str = get_message_id(identity_doc)
    upsert_identity_score_doc(
        job_preference_scores_col,
        job_id_str,
        identity_id_str,
        status=common_pb2.SCORING_STATUS_QUEUED,
        preference_scores=preference_scores,
        weighted_score_available=False,
    )


def compute_and_persist_aggregate(job_preference_scores_col, job_doc, identity_doc):
    job_id_str = get_message_id(job_doc)
    identity_id_str = get_message_id(identity_doc)

    score_doc = job_preference_scores_col.find_one(
        {
            "job_id": job_id_str,
            "identity_id": identity_id_str,
        }
    )

    if not score_doc:
        raise ValueError("No identity score document found to aggregate")

    preference_scores = score_doc.get("preference_scores", [])
    if not isinstance(preference_scores, list) or not preference_scores:
        raise ValueError("No preference scores found to aggregate")

    weighted_sum = 0.0
    total_weight = 0.0
    for doc in preference_scores:
        score_available = doc.get("score_available")
        if score_available is False:
            continue
        raw_score = doc.get("score", 0)
        if raw_score is None or isinstance(raw_score, bool):
            continue
        try:
            score = int(raw_score)
        except (TypeError, ValueError):
            continue
        weight = float(doc.get("preference_weight", 0))
        weighted_sum += score * weight
        total_weight += weight

    weighted_score = 0.0
    weighted_score_available = False
    if total_weight > 0:
        weighted_score = weighted_sum / total_weight
        weighted_score_available = True

    upsert_identity_score_doc(
        job_preference_scores_col,
        job_id_str,
        identity_id_str,
        status=common_pb2.SCORING_STATUS_QUEUED,
        preference_scores=preference_scores,
        weighted_score=weighted_score,
        weighted_score_available=weighted_score_available,
    )
    upsert_identity_score_doc(
        job_preference_scores_col,
        job_id_str,
        identity_id_str,
        status=common_pb2.SCORING_STATUS_SCORED,
        preference_scores=preference_scores,
        weighted_score=weighted_score,
        weighted_score_available=weighted_score_available,
    )


def _stored_preference_entry_is_reusable(stored, current_guidance: str) -> bool:
    if not isinstance(stored, dict):
        return False
    if stored.get("preference_guidance") != current_guidance:
        return False
    score_available = stored.get("score_available", True)
    if not isinstance(score_available, bool):
        return False
    if score_available:
        score = stored.get("score")
        if isinstance(score, bool) or not isinstance(score, int):
            return False
        if score < 0 or score > 5:
            return False
    else:
        score = stored.get("score", 0)
        if score is None:
            score = 0
        if isinstance(score, bool) or not isinstance(score, int) or score != 0:
            return False
    scored_at = stored.get("scored_at")
    if not isinstance(scored_at, dict) or "seconds" not in scored_at:
        return False
    return True


def _job_text_is_empty(job_doc) -> bool:
    title = str(get_field(job_doc, "title", "") or "").strip()
    location = str(get_field(job_doc, "location", "") or "").strip()
    description = str(get_field(job_doc, "description", "") or "").strip()
    return not (title or location or description)


def _publish_run_progress(
    redis_client,
    scoring_progress_channel,
    scoring_run_manager,
    identity_doc,
    scoring_state,
    *,
    failure_reason=None,
):
    if not scoring_state:
        return
    try:
        scoring_state, completed_run = scoring_run_manager.advance(identity_doc)
        if failure_reason:
            publish_scoring_progress(
                redis_client,
                scoring_progress_channel,
                scoring_state,
                "failed" if completed_run else "running",
                message="Scoring failed" if completed_run else "Scoring in progress",
                reason=failure_reason if completed_run else "",
            )
        else:
            publish_scoring_progress(
                redis_client,
                scoring_progress_channel,
                scoring_state,
                "completed" if completed_run else "running",
                message="Scoring completed" if completed_run else "Scoring in progress",
            )
    except Exception as exc:
        print(f"warn: Failed to publish scoring progress update: {exc}")


def _refresh_top_job_list(
    job_preference_scores_col,
    job_descriptions_col,
    companies_col,
    identity_id,
    job_id,
    limit=DEFAULT_TOP_JOBS_LIMIT,
):
    identity_id = str(identity_id or "")
    job_id = str(job_id or "")
    if not identity_id or not job_id:
        return
    top_job_lists_col = get_top_job_lists_collection(job_preference_scores_col)
    if top_job_lists_col is None:
        return
    try:
        apply_scoring_to_top_job_list(
            top_job_lists_col,
            job_descriptions_col,
            companies_col,
            job_preference_scores_col,
            identity_id,
            job_id,
            limit=limit or DEFAULT_TOP_JOBS_LIMIT,
        )
    except Exception as exc:
        print(
            f"warn: Failed to update top job list for identity '{identity_id}' job '{job_id}': "
            f"{type(exc).__name__}: {exc}"
        )


def process_scoring_job(
    job_id,
    job_descriptions_col,
    companies_col,
    identities_col,
    job_preference_scores_col,
    redis_client,
    scoring_progress_channel,
    scoring_run_manager,
    decision_provider=None,
    test_mode=False,
    identity_id=None,
    na_threshold=DEFAULT_AI_SCORER_NA_THRESHOLD,
    max_description_chars=None,
    max_preferences=None,
    max_guidance_chars=None,
    top_jobs_limit=DEFAULT_TOP_JOBS_LIMIT,
    **kwargs,
):
    if decision_provider is None:
        decision_provider = kwargs.pop("provider", None)
    kwargs.pop("model_name", None)
    if kwargs:
        raise TypeError(f"Unexpected keyword arguments: {sorted(kwargs)}")
    if max_preferences is None:
        max_preferences = DEFAULT_AI_SCORER_MAX_PREFERENCES
    if max_guidance_chars is None:
        max_guidance_chars = DEFAULT_AI_SCORER_MAX_GUIDANCE_CHARS

    metric_started = time.perf_counter()
    context, error = resolve_scoring_context(
        job_descriptions_col,
        companies_col,
        identities_col,
        job_id,
        identity_id=identity_id,
    )

    if error == "invalid_job_id":
        print(f"error: Invalid job_id '{job_id}'.")
        record_scorer_job("skipped", metric_started)
        return

    if error == "job_not_found":
        print(f"error: job_id '{job_id}' not found.")
        record_scorer_job("skipped", metric_started)
        return

    if context is None:
        print(f"error: Empty scoring context for job_id '{job_id}'.")
        record_scorer_job("skipped", metric_started)
        return

    job_doc, company_doc, identity_doc, enabled_preferences = context
    scoring_state = None
    if identity_doc:
        scoring_state, should_publish_start = scoring_run_manager.start_or_reuse(identity_doc)
        if scoring_state and should_publish_start:
            try:
                publish_scoring_progress(
                    redis_client,
                    scoring_progress_channel,
                    scoring_state,
                    "running",
                    message="Scoring started",
                )
            except Exception as exc:
                print(f"warn: Failed to publish scoring progress start event: {exc}")

    if job_doc and job_doc.get("is_open") is False:
        job_id_str = get_message_id(job_doc)
        identity_id_str = (
            get_message_id(identity_doc) if identity_doc else str(identity_id or "")
        )
        existing_doc = None
        if job_id_str and identity_id_str:
            existing_doc = job_preference_scores_col.find_one(
                {"job_id": job_id_str, "identity_id": identity_id_str}
            )
        preserved_existing_scores = bool(
            existing_doc and existing_doc.get("preference_scores")
        )
        if identity_id_str and not preserved_existing_scores:
            upsert_identity_score_doc(
                job_preference_scores_col,
                job_id_str,
                identity_id_str,
                status=common_pb2.SCORING_STATUS_SKIPPED,
                preference_scores=[],
                weighted_score_available=False,
            )
        print(
            "warn: Skipping job scoring due to closed job: "
            + safe_json_dump(
                {
                    "job_id": job_id_str,
                    "identity_id": identity_id_str,
                    "reason": "job_closed",
                    "preserved_existing_scores": preserved_existing_scores,
                }
            )
        )
        _publish_run_progress(
            redis_client,
            scoring_progress_channel,
            scoring_run_manager,
            identity_doc,
            scoring_state,
        )
        _refresh_top_job_list(
            job_preference_scores_col,
            job_descriptions_col,
            companies_col,
            identity_id_str,
            job_id_str,
            limit=top_jobs_limit,
        )
        record_scorer_job("skipped", metric_started)
        return

    if error in {"company_not_found", "identity_not_found", "no_enabled_preferences"}:
        if identity_doc:
            upsert_identity_score_doc(
                job_preference_scores_col,
                get_message_id(job_doc),
                get_message_id(identity_doc),
                status=common_pb2.SCORING_STATUS_SKIPPED,
                preference_scores=[],
                weighted_score_available=False,
            )
        elif error == "identity_not_found" and job_doc and identity_id:
            upsert_identity_score_doc(
                job_preference_scores_col,
                get_message_id(job_doc),
                str(identity_id),
                status=common_pb2.SCORING_STATUS_SKIPPED,
                preference_scores=[],
                weighted_score_available=False,
            )
        print(
            "warn: Skipping job scoring due to missing prerequisites: "
            + safe_json_dump(
                {
                    "job_id": str(job_id),
                    "identity_id": str(identity_id or ""),
                    "reason": error,
                }
            )
        )
        _publish_run_progress(
            redis_client,
            scoring_progress_channel,
            scoring_run_manager,
            identity_doc,
            scoring_state,
        )
        _refresh_top_job_list(
            job_preference_scores_col,
            job_descriptions_col,
            companies_col,
            get_message_id(identity_doc) if identity_doc else str(identity_id or ""),
            get_message_id(job_doc) if job_doc else str(job_id or ""),
            limit=top_jobs_limit,
        )
        record_scorer_job("skipped", metric_started)
        return

    job_proto = job_proto_from_doc(job_doc)
    identity_proto = identity_proto_from_doc(
        identity_doc,
        max_guidance_chars=max_guidance_chars,
    )
    enabled_preferences_proto = [pref for pref in identity_proto.preferences if pref.enabled]
    if max_preferences is not None and max_preferences > 0:
        enabled_preferences_proto = enabled_preferences_proto[:max_preferences]

    if not enabled_preferences_proto:
        upsert_identity_score_doc(
            job_preference_scores_col,
            get_message_id(job_proto),
            get_message_id(identity_proto),
            status=common_pb2.SCORING_STATUS_SKIPPED,
            preference_scores=[],
            weighted_score_available=False,
        )
        print(f"warn: Skipping job '{job_id}' due to missing preferences list.")
        _publish_run_progress(
            redis_client,
            scoring_progress_channel,
            scoring_run_manager,
            identity_doc,
            scoring_state,
        )
        _refresh_top_job_list(
            job_preference_scores_col,
            job_descriptions_col,
            companies_col,
            get_message_id(identity_proto),
            get_message_id(job_proto),
            limit=top_jobs_limit,
        )
        record_scorer_job("skipped", metric_started)
        return

    job_id_str = get_message_id(job_proto)
    identity_id_str = get_message_id(identity_proto)

    if _job_text_is_empty(job_doc):
        upsert_identity_score_doc(
            job_preference_scores_col,
            job_id_str,
            identity_id_str,
            status=common_pb2.SCORING_STATUS_SKIPPED,
            preference_scores=[],
            weighted_score_available=False,
        )
        print(
            "warn: Skipping job scoring due to empty job text: "
            + safe_json_dump({"job_id": job_id_str, "identity_id": identity_id_str})
        )
        _publish_run_progress(
            redis_client,
            scoring_progress_channel,
            scoring_run_manager,
            identity_doc,
            scoring_state,
        )
        _refresh_top_job_list(
            job_preference_scores_col,
            job_descriptions_col,
            companies_col,
            identity_id_str,
            job_id_str,
            limit=top_jobs_limit,
        )
        record_scorer_job("skipped", metric_started)
        return

    existing_pref_map = {}
    existing_doc = job_preference_scores_col.find_one(
        {"job_id": job_id_str, "identity_id": identity_id_str}
    )
    existing_doc_copy = copy.deepcopy(existing_doc) if existing_doc else None
    if existing_doc:
        for entry in (existing_doc.get("preference_scores") or []):
            pref_key = entry.get("preference_key", "")
            if pref_key:
                existing_pref_map[pref_key] = entry

    print(
        "debug: Per-preference scoring setup: "
        + safe_json_dump(
            {
                "job_id": job_id_str,
                "identity_id": identity_id_str,
                "enabled_preferences": len(enabled_preferences_proto),
                "existing_preferences": len(existing_pref_map),
                "test_mode": bool(test_mode),
            }
        )
    )

    upsert_identity_score_doc(
        job_preference_scores_col,
        job_id_str,
        identity_id_str,
        status=common_pb2.SCORING_STATUS_QUEUED,
        preference_scores=[],
        weighted_score_available=False,
    )

    try:
        merged_slots: list[dict[str, Any] | None] = [None] * len(enabled_preferences_proto)
        to_score: list[tuple[int, Any]] = []
        reused_count = 0

        for index, preference in enumerate(enabled_preferences_proto):
            pref_key = _preference_key(preference)
            current_guidance = _preference_guidance(preference, max_guidance_chars)
            stored = existing_pref_map.get(pref_key)
            if _stored_preference_entry_is_reusable(stored, current_guidance):
                reused = dict(stored)
                reused["preference_key"] = pref_key
                reused["preference_guidance"] = current_guidance
                reused["preference_weight"] = float(get_field(preference, "weight", 0) or 0)
                score_available = reused.get("score_available", True)
                reused["score_available"] = bool(score_available)
                reused["score"] = int(reused.get("score", 0) or 0) if score_available else 0
                reused.setdefault("scored_at", now_timestamp_dict())
                merged_slots[index] = reused
                reused_count += 1
                print(
                    "debug: Reusing stored preference score: "
                    + safe_json_dump(
                        {
                            "job_id": job_id_str,
                            "identity_id": identity_id_str,
                            "preference_key": pref_key,
                            "stored_score": reused.get("score"),
                            "score_available": reused.get("score_available", True),
                        }
                    )
                )
            else:
                reason = "no_existing_score" if not stored else "guidance_changed"
                to_score.append((index, preference))
                print(
                    "debug: Queueing preference for Gemini decision scoring: "
                    + safe_json_dump(
                        {
                            "job_id": job_id_str,
                            "identity_id": identity_id_str,
                            "preference_key": pref_key,
                            "reason": reason,
                        }
                    )
                )

        if to_score:
            score_results = score_preferences_batch(
                decision_provider,
                job_doc,
                [preference for _, preference in to_score],
                job_id=job_id_str,
                test_mode=bool(test_mode),
                na_threshold=na_threshold,
                max_description_chars=max_description_chars,
                max_preferences=max_preferences,
                max_guidance_chars=max_guidance_chars,
            )
            for (index, preference), score_result in zip(to_score, score_results):
                merged_slots[index] = build_preference_score_doc(
                    preference,
                    score_result,
                    max_guidance_chars=max_guidance_chars,
                )
                print(
                    "debug: Model score computed for preference: "
                    + safe_json_dump(
                        {
                            "job_id": job_id_str,
                            "identity_id": identity_id_str,
                            "preference_key": _preference_key(preference),
                            "score": score_result.get("score", 0),
                            "score_available": score_result.get("score_available", True),
                        }
                    )
                )

        preference_scores = [entry for entry in merged_slots if entry is not None]

        print(
            "info: Per-preference scoring summary: "
            + safe_json_dump(
                {
                    "job_id": job_id_str,
                    "identity_id": identity_id_str,
                    "enabled_preferences": len(enabled_preferences_proto),
                    "reused_preferences": reused_count,
                    "rescored_preferences": len(to_score),
                }
            )
        )

        persist_identity_scores(
            job_preference_scores_col,
            job_proto,
            identity_proto,
            preference_scores,
        )

        compute_and_persist_aggregate(
            job_preference_scores_col,
            job_proto,
            identity_proto,
        )

        _refresh_top_job_list(
            job_preference_scores_col,
            job_descriptions_col,
            companies_col,
            identity_id_str,
            job_id_str,
            limit=top_jobs_limit,
        )

        _publish_run_progress(
            redis_client,
            scoring_progress_channel,
            scoring_run_manager,
            identity_doc,
            scoring_state,
        )

        record_scorer_job("scored", metric_started)
        print(f"info: Successfully scored job '{job_id}'.")

    except GeminiBudgetExceeded:
        if existing_doc_copy:
            restored = copy.deepcopy(existing_doc_copy)
            restored.pop("_id", None)
            job_preference_scores_col.update_one(
                {"job_id": job_id_str, "identity_id": identity_id_str},
                {"$set": restored},
                upsert=True,
            )
        else:
            upsert_identity_score_doc(
                job_preference_scores_col,
                job_id_str,
                identity_id_str,
                status=common_pb2.SCORING_STATUS_QUEUED,
                preference_scores=[],
                weighted_score_available=False,
            )
        raise
    except Exception as exc:
        record_scorer_job("failed", metric_started)
        upsert_identity_score_doc(
            job_preference_scores_col,
            get_message_id(job_proto),
            get_message_id(identity_proto),
            status=common_pb2.SCORING_STATUS_FAILED,
            preference_scores=[],
            weighted_score_available=False,
        )
        _publish_run_progress(
            redis_client,
            scoring_progress_channel,
            scoring_run_manager,
            identity_doc,
            scoring_state,
            failure_reason="job_failed",
        )
        _refresh_top_job_list(
            job_preference_scores_col,
            job_descriptions_col,
            companies_col,
            get_message_id(identity_proto),
            get_message_id(job_proto),
            limit=top_jobs_limit,
        )
        error_text = str(exc)
        if len(error_text) > 500:
            error_text = error_text[:500]
        print(
            "error: Failed to score job: "
            + safe_json_dump(
                {
                    "job_id": str(job_id),
                    "identity_id": str(identity_id or ""),
                    "error_type": type(exc).__name__,
                    "error": error_text,
                }
            )
        )


def parse_worker_pool_size(raw_value):
    try:
        value = int(raw_value)
    except (TypeError, ValueError):
        print(f"warn: Invalid AI_SCORER_PARALLELISM='{raw_value}', falling back to 1")
        return 1

    if value <= 0:
        print(f"warn: AI_SCORER_PARALLELISM must be > 0 (got {value}), falling back to 1")
        return 1

    return value


REDIS_CONNECT_TIMEOUT = 5
REDIS_SOCKET_TIMEOUT = 60
REDIS_HEALTH_CHECK_INTERVAL = 30


def parse_sentinels(raw):
    if not raw:
        return None
    parsed = []
    for entry in raw.split(","):
        entry = entry.strip()
        if not entry:
            continue
        host, sep, port = entry.rpartition(":")
        if not host or not sep:
            continue
        try:
            parsed.append((host, int(port or 26379)))
        except ValueError:
            continue
    return parsed or None


def build_redis_client(redis_host, redis_port, sentinels=None, master_name=None):
    if sentinels and master_name:
        sentinel = redis.sentinel.Sentinel(
            sentinels,
            socket_connect_timeout=REDIS_CONNECT_TIMEOUT,
            socket_timeout=REDIS_SOCKET_TIMEOUT,
        )
        return sentinel.master_for(
            master_name,
            socket_keepalive=True,
            health_check_interval=REDIS_HEALTH_CHECK_INTERVAL,
        )
    return redis.Redis(
        host=redis_host,
        port=redis_port,
        socket_connect_timeout=REDIS_CONNECT_TIMEOUT,
        socket_timeout=REDIS_SOCKET_TIMEOUT,
        socket_keepalive=True,
        health_check_interval=REDIS_HEALTH_CHECK_INTERVAL,
    )


MONGO_CONNECT_TIMEOUT_MS = 10000
MONGO_SERVER_SELECTION_TIMEOUT_MS = 30000
MONGO_SOCKET_TIMEOUT_MS = 60000


def build_mongo_client(mongo_uri):
    return MongoClient(
        mongo_uri,
        connectTimeoutMS=MONGO_CONNECT_TIMEOUT_MS,
        serverSelectionTimeoutMS=MONGO_SERVER_SELECTION_TIMEOUT_MS,
        socketTimeoutMS=MONGO_SOCKET_TIMEOUT_MS,
    )


def ensure_score_collection_indexes(job_preference_scores_col):
    # Enforce single score document per (job_id, identity_id).
    job_preference_scores_col.create_index(
        [("job_id", ASCENDING), ("identity_id", ASCENDING)],
        unique=True,
        name="uq_job_identity_score",
    )


def scoring_worker_loop(
    worker_id,
    work_queue,
    global_db,
    mongo_client,
    redis_client,
    scoring_progress_channel,
    user_managers,
    user_managers_lock,
    scoring_config,
):
    provider = None
    http_client = None
    if not scoring_config.get("test_mode"):
        http_client = httpx.Client(
            timeout=httpx.Timeout(float(scoring_config.get("timeout") or DEFAULT_GEMINI_DECISION_TIMEOUT_SECONDS))
        )
        provider = build_decision_provider(scoring_config, client=http_client)
    print(f"info: Worker {worker_id} started")

    try:
        while True:
            item = work_queue.get()
            if item is None:
                work_queue.task_done()
                print(f"info: Worker {worker_id} stopping")
                return

            job_id = item["job_id"]
            user_id = item["user_id"]
            identity_id = item.get("identity_id") or None

            user_db = mongo_client[f"cover_letter_{user_id}"]
            identities_col = user_db["identities"]
            job_preference_scores_col = user_db["job-preference-scores"]

            with user_managers_lock:
                if user_id not in user_managers:
                    ensure_top_job_list_indexes(user_db[TOP_JOB_LISTS_COLLECTION])
                    user_managers[user_id] = ScoringRunManager(
                        global_db["job-descriptions"],
                        job_preference_scores_col,
                        user_id=user_id,
                    )
                scoring_run_manager = user_managers[user_id]

            print(f"info: Worker {worker_id} processing job '{job_id}' for user '{user_id}'")
            scorerActiveGauge.add({}, 1)
            try:
                process_scoring_job(
                    str(job_id),
                    global_db["job-descriptions"],
                    global_db["companies"],
                    identities_col,
                    job_preference_scores_col,
                    redis_client,
                    scoring_progress_channel,
                    scoring_run_manager,
                    decision_provider=provider,
                    test_mode=bool(scoring_config.get("test_mode")),
                    identity_id=identity_id,
                    na_threshold=scoring_config.get("na_threshold", DEFAULT_AI_SCORER_NA_THRESHOLD),
                    max_description_chars=scoring_config.get("max_description_chars"),
                    max_preferences=scoring_config.get("max_preferences", DEFAULT_AI_SCORER_MAX_PREFERENCES),
                    max_guidance_chars=scoring_config.get("max_guidance_chars", DEFAULT_AI_SCORER_MAX_GUIDANCE_CHARS),
                    top_jobs_limit=scoring_config.get("top_jobs_limit", DEFAULT_TOP_JOBS_LIMIT),
                )
            except GeminiBudgetExceeded as exc:
                queue_name = scoring_config.get("queue_name", "job_scoring_queue")
                requeued = requeue_deferred_scoring_item(
                    redis_client,
                    queue_name,
                    {
                        "job_id": str(job_id),
                        "user_id": user_id,
                        "identity_id": identity_id or "",
                        "raw_payload": item.get("raw_payload"),
                    },
                )
                if requeued:
                    print(
                        f"warn: Worker {worker_id} deferred job '{job_id}' due to Gemini budget: "
                        f"{exc.reason} retry_after={exc.retry_after_seconds}s"
                    )
                else:
                    print(
                        f"error: Worker {worker_id} failed to requeue deferred job '{job_id}'"
                    )
            except Exception as exc:
                print(
                    f"error: Worker {worker_id} failed while processing job '{job_id}': "
                    f"{type(exc).__name__}: {exc}"
                )
            finally:
                scorerActiveGauge.add({}, -1)
                work_queue.task_done()
    finally:
        if http_client is not None:
            http_client.close()


def requeue_deferred_scoring_item(redis_client, queue_name, item):
    raw_payload = item.get("raw_payload")
    if isinstance(raw_payload, (bytes, bytearray)):
        raw_payload = raw_payload.decode("utf-8", errors="replace")
    if not raw_payload:
        raw_payload = json.dumps(
            {
                "job_id": str(item.get("job_id") or ""),
                "user_id": str(item.get("user_id") or ""),
                "identity_id": str(item.get("identity_id") or ""),
            },
            sort_keys=True,
            separators=(",", ":"),
        )
    try:
        redis_client.zadd(
            queue_name,
            {raw_payload: int(time.time() * 1000)},
            nx=True,
        )
        return True
    except Exception as exc:
        print(f"error: Failed to requeue deferred scoring item: {type(exc).__name__}: {exc}")
        return False


def gemini_budget_backpressure_delay(gemini_budget, max_sleep=30.0):
    if gemini_budget is None:
        return 0.0
    blocked, retry_after = gemini_budget.check_blocked()
    if not blocked:
        return 0.0
    return min(max(1.0, float(retry_after)), float(max_sleep))


def dequeue_scoring_message(redis_client, queue_name, timeout=30):
    """Pop the oldest scoring message from a Redis sorted-set queue."""
    item = redis_client.bzpopmin([queue_name], timeout=timeout)
    if not item:
        return None
    return item[1]


def main():
    environ = os.environ
    redis_host = environ.get("REDIS_HOST", "localhost")
    redis_port = int(environ.get("REDIS_PORT", 6379))
    redis_sentinels = parse_sentinels(environ.get("REDIS_SENTINELS"))
    redis_master_name = environ.get("REDIS_MASTER_NAME") or None
    queue_name = environ.get("JOB_SCORING_QUEUE_NAME", "job_scoring_queue")
    scoring_progress_channel = environ.get(
        "SCORING_PROGRESS_CHANNEL_NAME", "scoring_progress_channel"
    )

    mongo_uri = environ.get("MONGO_HOST", "mongodb://localhost:27017/")
    mongo_db_name = environ.get("DB_NAME", "cover_letter_global")

    test_mode = environ.get("AI_SCORER_TEST_MODE", "0") == "1"
    token = resolve_gemini_token(environ)
    if not test_mode and not token:
        raise RuntimeError(
            "Environment variable GEMINI_TOKEN (or GEMINI_API_KEY) is required "
            "when AI_SCORER_TEST_MODE != 1"
        )

    na_threshold = resolve_na_threshold(environ.get("AI_SCORER_NA_THRESHOLD"))
    timeout = resolve_timeout_seconds(environ.get("GEMINI_DECISION_TIMEOUT_SECONDS"))
    max_retries = resolve_max_retries(environ.get("GEMINI_DECISION_MAX_RETRIES"))
    max_description_chars = resolve_max_description_chars(
        environ.get("AI_SCORER_MAX_DESCRIPTION_CHARS")
    )
    max_preferences = resolve_max_preferences(
        environ.get("AI_SCORER_MAX_PREFERENCES")
    )
    max_guidance_chars = resolve_max_guidance_chars(
        environ.get("AI_SCORER_MAX_GUIDANCE_CHARS")
    )
    model = (
        str(environ.get("GEMINI_DECISION_MODEL", "") or "").strip()
        or DEFAULT_GEMINI_DECISION_MODEL
    )
    base_url = (
        str(environ.get("GEMINI_DECISION_BASE_URL", "") or "").strip()
        or DEFAULT_GEMINI_BASE_URL
    )
    decisions_path = (
        str(environ.get("GEMINI_DECISIONS_PATH", "") or "").strip()
        or DEFAULT_DECISIONS_PATH
    )
    worker_pool_size = parse_worker_pool_size(environ.get("AI_SCORER_PARALLELISM", "1"))
    top_jobs_limit = resolve_top_jobs_limit(environ.get(TOP_JOBS_LIMIT_ENV))
    gemini_daily_request_limit = resolve_gemini_daily_request_limit(
        environ.get("AI_SCORER_GEMINI_DAILY_REQUEST_LIMIT")
    )
    gemini_daily_token_limit = resolve_gemini_daily_token_limit(
        environ.get("AI_SCORER_GEMINI_DAILY_TOKEN_LIMIT")
    )

    scoring_config = {
        "test_mode": test_mode,
        "api_key": token,
        "model": model,
        "base_url": base_url,
        "decisions_path": decisions_path,
        "timeout": timeout,
        "max_retries": max_retries,
        "na_threshold": na_threshold,
        "max_description_chars": max_description_chars,
        "max_preferences": max_preferences,
        "max_guidance_chars": max_guidance_chars,
        "top_jobs_limit": top_jobs_limit,
        "queue_name": queue_name,
    }

    client = build_mongo_client(mongo_uri)
    global_db = client[mongo_db_name]
    global_db["job-descriptions"]
    global_db["companies"]

    redis_client = build_redis_client(redis_host, redis_port, redis_sentinels, redis_master_name)
    gemini_budget = None
    if not test_mode:
        gemini_budget = GeminiBudgetGuard(
            redis_client,
            gemini_daily_request_limit,
            gemini_daily_token_limit,
        )
        scoring_config["before_request"] = gemini_budget.reserve_request
        scoring_config["on_usage"] = gemini_budget.record_usage

    user_managers: dict[str, ScoringRunManager] = {}
    user_managers_lock = threading.Lock()

    queue_collector = make_redis_queue_collector(
        lambda: redis_client,
        [queue_name],
        zset_queues=[queue_name],
    )
    start_metrics_server("ai-scorer", collectors=[queue_collector])
    work_queue: queue.Queue[dict | None] = queue.Queue(maxsize=max(1, worker_pool_size * 4))
    worker_threads = []
    for worker_id in range(worker_pool_size):
        worker_thread = threading.Thread(
            target=scoring_worker_loop,
            args=(
                worker_id,
                work_queue,
                global_db,
                client,
                redis_client,
                scoring_progress_channel,
                user_managers,
                user_managers_lock,
                scoring_config,
            ),
            daemon=True,
        )
        worker_thread.start()
        worker_threads.append(worker_thread)

    print(f"info: Listening for messages on Redis queue '{queue_name}'...")
    print(f"info: Publishing progress on Redis channel '{scoring_progress_channel}'...")
    print(f"info: Global Mongo DB '{mongo_db_name}' at '{mongo_uri}'")
    print(f"info: Test mode = {test_mode}")
    print(f"info: Gemini Decisions model = {model}")
    print(f"info: AI_SCORER_NA_THRESHOLD = {na_threshold}")
    print(f"info: AI_SCORER_PARALLELISM (worker pool size) = {worker_pool_size}")
    print(f"info: AI_SCORER_MAX_PREFERENCES = {max_preferences}")
    print(f"info: AI_SCORER_MAX_GUIDANCE_CHARS = {max_guidance_chars}")
    print(f"info: TOP_JOBS_LIMIT = {top_jobs_limit}")
    print(f"info: AI_SCORER_GEMINI_DAILY_REQUEST_LIMIT = {gemini_daily_request_limit}")
    print(f"info: AI_SCORER_GEMINI_DAILY_TOKEN_LIMIT = {gemini_daily_token_limit}")

    try:
        while True:
            try:
                delay = gemini_budget_backpressure_delay(gemini_budget)
                if delay > 0:
                    time.sleep(delay)
                    continue
                data = dequeue_scoring_message(redis_client, queue_name, timeout=30)
                if data is None:
                    continue

                try:
                    raw_payload = data.decode("utf-8") if isinstance(data, (bytes, bytearray)) else str(data)
                    payload = json.loads(raw_payload)
                except Exception as exc:
                    scorerInvalidMessages.inc({"reason": "invalid_json"})
                    print(f"error: Invalid JSON in queue message: {exc}")
                    continue

                job_id = payload.get("job_id")
                user_id = str(payload.get("user_id") or "").strip()
                identity_id = str(payload.get("identity_id") or "").strip()
                if not job_id:
                    scorerInvalidMessages.inc({"reason": "missing_job_id"})
                    print("error: Missing required field 'job_id'.")
                    continue
                if not user_id:
                    scorerInvalidMessages.inc({"reason": "missing_user_id"})
                    print("error: Missing required field 'user_id'.")
                    continue
                if not identity_id:
                    scorerInvalidMessages.inc({"reason": "missing_identity_id"})
                    print("error: Missing required field 'identity_id'.")
                    continue

                work_queue.put(
                    {
                        "job_id": str(job_id),
                        "user_id": user_id,
                        "identity_id": identity_id,
                        "raw_payload": raw_payload,
                    }
                )

            except Exception as exc:
                print(f"error: Error while consuming queue: {exc}")
                redis_client = build_redis_client(redis_host, redis_port, redis_sentinels, redis_master_name)
                print(f"info: Reconnected to Redis at {redis_host}:{redis_port}")
                time.sleep(5)
    finally:
        for _ in worker_threads:
            work_queue.put(None)
        for worker_thread in worker_threads:
            worker_thread.join(timeout=5)


if __name__ == "__main__":
    main()
