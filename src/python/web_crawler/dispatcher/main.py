from __future__ import annotations

import argparse
import logging
import time
import uuid
from datetime import datetime, timezone

import redis

from src.python.common import common_pb2
from src.python.web_crawler.active_runs import (
    active_run_count,
    claim_identity,
    cleanup_unpushed_workflows,
    register_active_run,
    release_identity,
)
from src.python.common.observability import counter, gauge
from src.python.web_crawler.config import CrawlerConfig
from src.python.web_crawler.metrics_helpers import start_worker_metrics
from src.python.web_crawler.redis_client import connect_redis
from src.python.web_crawler.scoring_queue import enqueue_scoring_job
from src.python.web_crawler.db import get_database, get_user_database
from src.python.web_crawler.progress import publish_progress, utc_timestamp
from src.python.web_crawler.trigger_queue import pop_trigger
from src.python.web_crawler.workflow_messages import (
    company_discovery_event_to_json,
    crawl_trigger_to_dict,
    workflow_dispatch_to_json,
)

logging.basicConfig(level=logging.DEBUG, format="%(levelname)s %(name)s: %(message)s")
logger = logging.getLogger(__name__)

_SCORE_ELIGIBLE_STATUSES = {"failed", "skipped"}

dispatcherTriggers = counter("coverletter_dispatcher_triggers_total", "Crawl triggers processed by the dispatcher.")
dispatcherLastSuccess = gauge("coverletter_dispatcher_last_success_timestamp_seconds", "Unix timestamp of the last dispatched crawl trigger.")
activeCrawlsGauge = gauge("coverletter_active_crawls", "Number of active crawl runs tracked in Redis.")


def _new_workflow_run_id() -> str:
    return uuid.uuid4().hex


def _connect_redis(config: CrawlerConfig) -> redis.Redis:
    client = connect_redis(config, decode_responses=True)
    client.ping()
    return client


def _query_companies_needing_enrichment(database) -> list[str]:
    """Return hex _id strings for companies that still need ATS enrichment."""
    companies = database["companies"]
    now = datetime.now(timezone.utc)
    cursor = companies.find(
        {
            "$and": [
                {"enrichment_ats_enrichment_terminal_failure": {"$exists": False}},
                {
                    "$or": [
                        {"ats_provider": {"$in": [None, ""]}},
                        {"ats_provider": {"$exists": False}},
                        {"ats_slug": {"$in": [None, ""]}},
                        {"ats_slug": {"$exists": False}},
                    ]
                },
                {
                    "$or": [
                        {
                            "heuristic_careers_enrichment.next_retry_at": {
                                "$exists": False
                            }
                        },
                        {"heuristic_careers_enrichment.next_retry_at": None},
                        {"heuristic_careers_enrichment.next_retry_at": {"$lte": now}},
                    ]
                },
            ]
        },
        {"_id": 1},
    )
    return [str(doc["_id"]) for doc in cursor]


def enqueue_scoring_if_needed(
    redis_client: redis.Redis,
    config: CrawlerConfig,
    *,
    job_id: str,
    user_id: str,
    identity_id: str,
) -> None:
    """Enqueue job scoring if no terminal score exists for this (job_id, identity_id) pair."""
    if not user_id or not identity_id:
        logger.debug(
            "dispatcher: skipping scoring enqueue for %s (missing user_id or identity_id)",
            job_id,
        )
        return

    try:
        user_db = get_user_database(config, user_id)
        score_doc = user_db["job-preference-scores"].find_one(
            {"job_id": job_id, "identity_id": identity_id},
            {"scoring_status": 1},
        )
        if score_doc is not None and score_doc.get("scoring_status") not in _SCORE_ELIGIBLE_STATUSES:
            logger.debug(
                "dispatcher: scoring already exists for job %s identity %s (status=%s), skipping enqueue",
                job_id,
                identity_id,
                score_doc.get("scoring_status"),
            )
            return

        payload = {"job_id": job_id, "user_id": user_id, "identity_id": identity_id}
        if enqueue_scoring_job(redis_client, config.job_scoring_queue_name, payload):
            logger.info("dispatcher: enqueued scoring for job %s identity %s", job_id, identity_id)
        else:
            logger.debug(
                "dispatcher: scoring message already queued for job %s identity %s",
                job_id,
                identity_id,
            )
    except Exception as exc:
        logger.warning("dispatcher: failed to enqueue scoring for job %s: %s", job_id, exc)


def _enrichment_fanout_key(company_id: str) -> str:
    return f"coverletter:crawler:enrichment-fanout:{company_id}"


def _claim_enrichment_fanout(redis_client: redis.Redis, config: CrawlerConfig, company_id: str) -> bool:
    return bool(
        redis_client.set(
            _enrichment_fanout_key(company_id),
            "1",
            nx=True,
            ex=max(1, int(config.crawler_enrichment_fanout_cooldown_seconds)),
        )
    )


def _fan_out_enrichment_events(
    redis_client: redis.Redis,
    config: CrawlerConfig,
    database,
    *,
    run_id: str,
    identity_id: str,
    user_id: str,
) -> int:
    """Push bounded, deduplicated CompanyDiscoveryEvents for unenriched companies."""
    company_ids = _query_companies_needing_enrichment(database)
    workflow_run_id = _new_workflow_run_id()
    emitted = 0
    skipped = 0
    max_per_trigger = max(1, int(config.crawler_enrichment_fanout_max_per_trigger))
    for company_id in company_ids:
        if emitted >= max_per_trigger:
            break
        try:
            claimed = _claim_enrichment_fanout(redis_client, config, company_id)
        except Exception as exc:
            skipped += 1
            logger.warning("failed to claim enrichment fan-out for company %s: %s", company_id, exc)
            continue
        if not claimed:
            skipped += 1
            continue
        try:
            event = common_pb2.CompanyDiscoveryEvent(
                run_id=run_id,
                workflow_run_id=workflow_run_id,
                workflow_id="dispatcher",
                identity_id=identity_id,
                company_id=company_id,
                reason="no_ats_slug",
                user_id=user_id,
            )
            event.emitted_at.CopyFrom(utc_timestamp())
            redis_client.rpush(
                config.crawler_enrichment_ats_enrichment_queue_name,
                company_discovery_event_to_json(event),
            )
            emitted += 1
        except Exception as exc:
            try:
                redis_client.delete(_enrichment_fanout_key(company_id))
            except Exception:
                pass
            logger.warning("failed to emit enrichment event for company %s: %s", company_id, exc)
    logger.info(
        "fanned out %d enrichment events (skipped %d) run_id=%s identity_id=%s cap=%d",
        emitted,
        skipped,
        run_id,
        identity_id,
        max_per_trigger,
    )
    return emitted


def _build_workflow_dispatch(
    *,
    run_id: str,
    identity_id: str,
    user_id: str,
    workflow_id: str,
    queue_name: str,
) -> tuple[str, common_pb2.WorkflowDispatchMessage]:
    workflow_run_id = _new_workflow_run_id()
    dispatch = common_pb2.WorkflowDispatchMessage(
        run_id=run_id,
        workflow_run_id=workflow_run_id,
        workflow_id=workflow_id,
        identity_id=identity_id,
        user_id=user_id,
        trigger_kind="public_crawl",
        attempt=1,
    )
    dispatch.dispatched_at.CopyFrom(utc_timestamp())
    return queue_name, dispatch


def _dispatch_workflow(
    redis_client: redis.Redis,
    config: CrawlerConfig,
    *,
    run_id: str,
    identity_id: str,
    user_id: str,
    workflow_id: str,
    queue_name: str,
) -> str:
    target_queue, dispatch = _build_workflow_dispatch(
        run_id=run_id,
        identity_id=identity_id,
        user_id=user_id,
        workflow_id=workflow_id,
        queue_name=queue_name,
    )
    redis_client.rpush(target_queue, workflow_dispatch_to_json(dispatch))
    return dispatch.workflow_run_id


def _workflow_targets(config: CrawlerConfig) -> list[tuple[str, str]]:
    return [
        ("crawler_ycombinator", config.crawler_ycombinator_queue_name),
        ("crawler_hackernews", config.crawler_hackernews_queue_name),
        ("crawler_ats_job_extraction", config.crawler_ats_job_extraction_queue_name),
        ("crawler_levelsfyi", config.crawler_levelsfyi_queue_name),
        ("crawler_4dayweek", config.crawler_4dayweek_queue_name),
    ]


def process_one_trigger(redis_client: redis.Redis, config: CrawlerConfig) -> bool:
    try:
        payload = pop_trigger(redis_client, config.crawler_trigger_queue_name)
    except Exception as exc:
        logger.warning("invalid crawler trigger payload: %s", exc)
        return True
    if payload is None:
        return False

    identity_id = payload.identity_id.strip()
    run_id = payload.run_id.strip()
    user_id = payload.user_id.strip()
    if not identity_id or not run_id or not user_id:
        dispatcherTriggers.inc({"outcome": "invalid"})
        logger.warning(
            "crawler trigger payload missing required keys: %s",
            crawl_trigger_to_dict(payload),
        )
        return True

    if not claim_identity(
        redis_client,
        identity_id,
        run_id,
        config.crawler_active_run_ttl_seconds,
    ):
        dispatcherTriggers.inc({"outcome": "rejected_already_running"})
        logger.info(
            "rejecting crawl run_id=%s identity_id=%s: identity already has an active crawl",
            run_id,
            identity_id,
        )
        publish_progress(
            redis_client,
            config,
            run_id=run_id,
            identity_id=identity_id,
            user_id=user_id,
            status="rejected",
            workflow="queued",
            estimated_total=1,
            completed=0,
            started_at=None,
            finished_at=utc_timestamp(),
            message="A crawl is already running for this identity",
            reason="already_running",
        )
        return True

    registered = False
    try:
        dispatches: list[tuple[str, common_pb2.WorkflowDispatchMessage]] = [
            _build_workflow_dispatch(
                run_id=run_id,
                identity_id=identity_id,
                user_id=user_id,
                workflow_id=workflow_id,
                queue_name=queue_name,
            )
            for workflow_id, queue_name in _workflow_targets(config)
        ]
        workflow_run_ids = [dispatch.workflow_run_id for _, dispatch in dispatches]
        register_active_run(
            redis_client,
            run_id=run_id,
            identity_id=identity_id,
            user_id=user_id,
            workflow_run_ids=workflow_run_ids,
            ttl_seconds=config.crawler_active_run_ttl_seconds,
        )
        registered = True

        publish_progress(
            redis_client,
            config,
            run_id=run_id,
            identity_id=identity_id,
            user_id=user_id,
            status="queued",
            workflow="queued",
            estimated_total=1,
            completed=0,
            started_at=None,
            message="Worker picked up queued crawl request",
        )

        for index, (queue_name, dispatch) in enumerate(dispatches):
            try:
                redis_client.rpush(queue_name, workflow_dispatch_to_json(dispatch))
            except Exception:
                unpushed = [
                    pending.workflow_run_id
                    for _, pending in dispatches[index:]
                ]
                try:
                    cleanup_unpushed_workflows(
                        redis_client,
                        run_id=run_id,
                        identity_id=identity_id,
                        workflow_run_ids=unpushed,
                    )
                except Exception as cleanup_exc:
                    logger.warning(
                        "failed to clean up active crawl state run_id=%s: %s",
                        run_id,
                        cleanup_exc,
                    )
                raise
            logger.info(
                "dispatched %s run_id=%s workflow_run_id=%s identity_id=%s",
                dispatch.workflow_id,
                run_id,
                dispatch.workflow_run_id,
                identity_id,
            )
    except Exception:
        if not registered:
            try:
                release_identity(redis_client, identity_id, run_id)
            except Exception:
                pass
        raise

    database = get_database(config)
    _fan_out_enrichment_events(
        redis_client,
        config,
        database,
        run_id=run_id,
        identity_id=identity_id,
        user_id=user_id,
    )
    dispatcherTriggers.inc({"outcome": "dispatched"})
    dispatcherLastSuccess.set({}, time.time())
    return True


def worker_main(config: CrawlerConfig) -> None:
    redis_client: redis.Redis | None = None
    max_concurrent = max(1, int(config.crawler_max_concurrent_runs))

    while True:
        try:
            if redis_client is None:
                redis_client = _connect_redis(config)
                logger.info("connected to redis at %s:%s", config.redis_host, config.redis_port)

            active_count = active_run_count(redis_client, prune=True)
            if active_count >= max_concurrent:
                time.sleep(2)
                continue

            if not process_one_trigger(redis_client, config):
                time.sleep(1)

        except Exception as exc:
            logger.warning("worker loop error: %s", exc)
            redis_client = None
            time.sleep(2)


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(description="Run the web crawler orchestrator")
    parser.add_argument("--worker", action="store_true", required=True, help="Run as a long-lived Redis queue worker")
    return parser


def main() -> None:
    build_parser().parse_args()
    config = CrawlerConfig.from_env()

    def collect_active_crawls(client) -> None:
        try:
            activeCrawlsGauge.set({}, float(client.hlen("coverletter:crawler:active_runs") or 0))
        except Exception:
            pass

    start_worker_metrics(
        "web-crawler",
        config,
        [config.crawler_trigger_queue_name],
        zset_queues=[config.crawler_trigger_queue_name],
        extra_collector=collect_active_crawls,
    )
    worker_main(config)


if __name__ == "__main__":
    main()
