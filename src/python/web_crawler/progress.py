from __future__ import annotations

import json
import logging
from datetime import datetime, timezone

from google.protobuf.timestamp_pb2 import Timestamp
import redis

from src.python.common import common_pb2
from src.python.common.observability import counter, gauge, histogram
from src.python.web_crawler.active_runs import complete_active_workflow, refresh_active_run
from src.python.web_crawler.config import CrawlerConfig
from src.python.web_crawler.workflow_messages import crawl_progress_to_dict

logger = logging.getLogger(__name__)

workflowRuns = counter("coverletter_workflow_runs_total", "Workflow terminal outcomes.")
workflowDuration = histogram("coverletter_workflow_duration_seconds", "Workflow execution duration in seconds.")
workflowLastSuccess = gauge("coverletter_workflow_last_success_timestamp_seconds", "Unix timestamp of the last successful workflow completion.")
workflowCompletedItems = counter("coverletter_workflow_completed_items_total", "Items reported completed by workflows.")
workflowLastFailure = gauge("coverletter_workflow_last_failure_timestamp_seconds", "Unix timestamp of the last failed workflow.")

_WORKFLOW_MESSAGES = {
    "queued": "Waiting for worker pickup",
    "crawler_ycombinator": "Collecting Y Combinator company candidates",
    "crawler_hackernews": "Collecting Hacker News company candidates",
    "enrichment_ats_enrichment": "Resolving ATS providers and slugs",
    "enrichment_heuristic_careers": "Searching company websites for careers pages",
    "crawler_ats_job_extraction": "Fetching ATS job postings",
    "crawler_4dayweek": "Collecting 4dayweek jobs",
    "crawler_levelsfyi": "Collecting Levels.fyi jobs",
    "enrichment_retiring_jobs": "Retiring stale job postings",
    "finalizing": "Finalizing crawl run",
}


def utc_timestamp() -> Timestamp:
    now = datetime.now(timezone.utc)
    timestamp = Timestamp()
    timestamp.FromDatetime(now)
    return timestamp


def publish_progress(
    redis_client: redis.Redis | None,
    config: CrawlerConfig,
    *,
    run_id: str,
    identity_id: str,
    user_id: str,
    status: str,
    workflow: str,
    estimated_total: int,
    completed: int,
    started_at: Timestamp | None,
    finished_at: Timestamp | None = None,
    message: str | None = None,
    reason: str = "",
    workflow_id: str = "",
    workflow_run_id: str = "",
) -> None:
    if redis_client is None:
        return

    percent = 0
    if estimated_total > 0:
        percent = max(0, min(100, int((completed / estimated_total) * 100)))

    payload = common_pb2.CrawlProgress(
        run_id=run_id,
        workflow_run_id=workflow_run_id,
        workflow_id=workflow_id,
        identity_id=identity_id,
        user_id=user_id,
        status=status,
        workflow=workflow,
        message=message or _WORKFLOW_MESSAGES.get(workflow, ""),
        estimated_total=estimated_total,
        completed=completed,
        percent=percent,
        reason=reason,
    )
    payload.updated_at.CopyFrom(utc_timestamp())
    if started_at is not None:
        payload.started_at.CopyFrom(started_at)
    if finished_at is not None:
        payload.finished_at.CopyFrom(finished_at)

    if workflow_id.startswith("crawler_"):
        if status == "running":
            refresh_active_run(
                redis_client,
                run_id=run_id,
                identity_id=identity_id,
                ttl_seconds=config.crawler_active_run_ttl_seconds,
            )
        elif status in {"completed", "failed", "rejected"}:
            complete_active_workflow(
                redis_client,
                run_id=run_id,
                identity_id=identity_id,
                workflow_run_id=workflow_run_id,
                cooldown_seconds=config.crawler_completion_cooldown_seconds,
            )

    try:
        redis_client.publish(
            config.crawler_progress_channel_name,
            json.dumps(crawl_progress_to_dict(payload)),
        )
    except Exception as exc:
        logger.warning("failed to publish crawl progress for run %s: %s", run_id, exc)

    try:
        if status in {"completed", "failed", "rejected"}:
            workflow_name = workflow_id or workflow or "unknown"
            workflowRuns.inc({"workflow": workflow_name, "outcome": status})
            now_ts = payload.updated_at.seconds + payload.updated_at.nanos / 1e9
            if status == "completed":
                workflowLastSuccess.set({"workflow": workflow_name}, now_ts)
                if completed and completed > 0:
                    workflowCompletedItems.inc(
                        {"workflow": workflow_name}, float(completed)
                    )
            else:
                workflowLastFailure.set({"workflow": workflow_name}, now_ts)
            if started_at is not None:
                started_ts = started_at.seconds + started_at.nanos / 1e9
                duration = now_ts - started_ts
                if duration >= 0:
                    workflowDuration.observe(duration, {"workflow": workflow_name})
    except Exception:
        pass
