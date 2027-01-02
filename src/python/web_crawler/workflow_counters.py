from __future__ import annotations

import logging
from datetime import datetime, timezone
from typing import Any

from src.python.web_crawler.config import CrawlerConfig
from src.python.web_crawler.db import get_database

logger = logging.getLogger(__name__)

STATS_COLLECTION = "stats"
WORKFLOW_COUNTERS_DOC_ID = "crawler_workflow_cumulative_jobs"
WORKFLOW_COUNTERS_FIELD = "discovered_jobs_by_workflow"
INSERTED_JOBS_BY_WORKFLOW_FIELD = "inserted_jobs_by_workflow"
UPDATED_JOBS_BY_WORKFLOW_FIELD = "updated_jobs_by_workflow"
DISCOVERED_COMPANIES_BY_WORKFLOW_FIELD = "discovered_companies_by_workflow"
INSERTED_COMPANIES_BY_WORKFLOW_FIELD = "inserted_companies_by_workflow"
UPDATED_COMPANIES_BY_WORKFLOW_FIELD = "updated_companies_by_workflow"
LAST_RUNS_DOC_ID = "crawler_workflow_last_runs"
LAST_RUNS_HISTORY_LIMIT = 20

_COMPANY_ONLY_WORKFLOWS = {"crawler_ycombinator", "crawler_hackernews"}


def _as_utc_datetime(value: Any) -> datetime | None:
    if value is None:
        return None
    if isinstance(value, datetime):
        if value.tzinfo is None:
            return value.replace(tzinfo=timezone.utc)
        return value.astimezone(timezone.utc)
    seconds = getattr(value, "seconds", None)
    if seconds is None:
        return None
    nanos = int(getattr(value, "nanos", 0) or 0)
    return datetime.fromtimestamp(seconds + nanos / 1_000_000_000, tz=timezone.utc)


def _duration_ms(started_at: Any, finished_at: datetime) -> int:
    started = _as_utc_datetime(started_at)
    if started is None:
        return 0
    return max(0, int((finished_at - started).total_seconds() * 1000))


def _non_negative_int(value: Any) -> int:
    try:
        return max(0, int(value or 0))
    except (TypeError, ValueError):
        return 0


def record_workflow_run(
    config: CrawlerConfig,
    *,
    workflow_id: str,
    run_id: str,
    workflow_run_id: str,
    status: str,
    started_at: Any = None,
    finished_at: Any = None,
    inserted_jobs: int = 0,
    updated_jobs: int = 0,
    inserted_companies: int = 0,
    updated_companies: int = 0,
    skipped: int = 0,
    failed: int = 0,
    reason: str = "",
) -> None:
    """Persist cumulative workflow counters and bounded recent run history.

    Completed runs update both cumulative counters and the persisted last-run
    document. Failed runs are appended to history without replacing the last
    completed run.
    """
    workflow_id = (workflow_id or "").strip()
    if not workflow_id or status not in {"completed", "failed"}:
        return

    finished = _as_utc_datetime(finished_at) or datetime.now(timezone.utc)
    inserted_jobs = _non_negative_int(inserted_jobs)
    updated_jobs = _non_negative_int(updated_jobs)
    inserted_companies = _non_negative_int(inserted_companies)
    updated_companies = _non_negative_int(updated_companies)
    entry = {
        "run_id": (run_id or "").strip(),
        "workflow_run_id": (workflow_run_id or "").strip(),
        "status": status,
        "completed_at": finished,
        "duration_ms": _duration_ms(started_at, finished),
        "inserted_jobs": inserted_jobs,
        "updated_jobs": updated_jobs,
        "discovered_jobs": inserted_jobs + updated_jobs,
        "inserted_companies": inserted_companies,
        "updated_companies": updated_companies,
        "discovered_companies": inserted_companies + updated_companies,
        "skipped": _non_negative_int(skipped),
        "failed": _non_negative_int(failed),
        "reason": reason or "",
    }

    try:
        database = get_database(config)
        stats_collection = database[STATS_COLLECTION]

        if status == "completed":
            if workflow_id in _COMPANY_ONLY_WORKFLOWS:
                legacy_delta = inserted_companies + updated_companies
            else:
                legacy_delta = inserted_jobs + updated_jobs

            increments: dict[str, int] = {}
            if legacy_delta > 0:
                increments[f"{WORKFLOW_COUNTERS_FIELD}.{workflow_id}"] = legacy_delta

            counter_updates = [
                (INSERTED_JOBS_BY_WORKFLOW_FIELD, inserted_jobs),
                (UPDATED_JOBS_BY_WORKFLOW_FIELD, updated_jobs),
                (DISCOVERED_COMPANIES_BY_WORKFLOW_FIELD, inserted_companies + updated_companies),
                (INSERTED_COMPANIES_BY_WORKFLOW_FIELD, inserted_companies),
                (UPDATED_COMPANIES_BY_WORKFLOW_FIELD, updated_companies),
            ]
            for field_name, delta in counter_updates:
                if delta > 0:
                    increments[f"{field_name}.{workflow_id}"] = delta

            if increments:
                stats_collection.update_one(
                    {"_id": WORKFLOW_COUNTERS_DOC_ID},
                    {"$inc": increments},
                    upsert=True,
                )

            stats_collection.update_one(
                {"_id": LAST_RUNS_DOC_ID},
                {
                    "$set": {f"last_completed_by_workflow.{workflow_id}": entry},
                    "$push": {
                        f"history_by_workflow.{workflow_id}": {
                            "$each": [entry],
                            "$slice": -LAST_RUNS_HISTORY_LIMIT,
                        }
                    },
                },
                upsert=True,
            )
            return

        stats_collection.update_one(
            {"_id": LAST_RUNS_DOC_ID},
            {
                "$push": {
                    f"history_by_workflow.{workflow_id}": {
                        "$each": [entry],
                        "$slice": -LAST_RUNS_HISTORY_LIMIT,
                    }
                }
            },
            upsert=True,
        )
    except Exception as exc:
        logger.warning(
            "failed to record workflow run workflow=%s status=%s run_id=%s: %s",
            workflow_id,
            status,
            run_id,
            exc,
        )


def increment_discovered_jobs_counter(
    config: CrawlerConfig,
    *,
    workflow_id: str,
    delta: int,
) -> None:
    """Legacy cumulative-only counter writer kept for compatibility."""
    if not workflow_id or delta <= 0:
        return

    try:
        database = get_database(config)
        stats_collection = database[STATS_COLLECTION]
        stats_collection.update_one(
            {"_id": WORKFLOW_COUNTERS_DOC_ID},
            {
                "$inc": {f"{WORKFLOW_COUNTERS_FIELD}.{workflow_id}": int(delta)},
            },
            upsert=True,
        )
    except Exception as exc:
        logger.warning(
            "failed to increment cumulative discovered jobs counter workflow=%s delta=%s: %s",
            workflow_id,
            delta,
            exc,
        )
