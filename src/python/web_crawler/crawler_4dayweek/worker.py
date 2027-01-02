from __future__ import annotations

import argparse
import logging
import time
from typing import cast

import redis

from src.python.web_crawler.config import CrawlerConfig
from src.python.web_crawler.metrics_helpers import start_worker_metrics
from src.python.web_crawler.redis_client import connect_redis
from src.python.web_crawler.crawler_4dayweek.workflow import _WORKFLOW_ID, _emit_enrichment_events, run_crawler_4dayweek
from src.python.web_crawler.db import get_database, get_user_database
from src.python.web_crawler.progress import publish_progress, utc_timestamp
from src.python.web_crawler.workflow_counters import record_workflow_run
from src.python.web_crawler.workflow_messages import parse_workflow_dispatch

logging.basicConfig(level=logging.DEBUG, format="%(levelname)s %(name)s: %(message)s")
logger = logging.getLogger(__name__)


def _connect_redis(config: CrawlerConfig) -> redis.Redis:
    client = connect_redis(config, decode_responses=True)
    client.ping()
    return client


def worker_main(config: CrawlerConfig) -> None:
    redis_client: redis.Redis | None = None

    while True:
        try:
            if redis_client is None:
                redis_client = _connect_redis(config)
                logger.info("crawler_4dayweek connected to redis at %s:%s", config.redis_host, config.redis_port)

            queue_item = cast(
                tuple[str, str] | None,
                redis_client.blpop([config.crawler_4dayweek_queue_name], timeout=30),
            )
            if not queue_item:
                continue

            _, raw_payload = queue_item
            try:
                message = parse_workflow_dispatch(raw_payload)
            except Exception as exc:
                logger.warning("crawler_4dayweek: invalid workflow dispatch payload: %s", exc)
                continue

            run_id = message.run_id.strip()
            workflow_run_id = message.workflow_run_id.strip()
            identity_id = message.identity_id.strip()
            user_id = message.user_id.strip()

            if not run_id or not identity_id or not user_id:
                logger.warning("crawler_4dayweek: dispatch message missing run_id, identity_id, or user_id: %s", raw_payload)
                continue

            started_at = utc_timestamp()
            publish_progress(
                redis_client,
                config,
                run_id=run_id,
                identity_id=identity_id,
                user_id=user_id,
                status="running",
                workflow=_WORKFLOW_ID,
                estimated_total=1,
                completed=0,
                started_at=started_at,
                workflow_id=_WORKFLOW_ID,
                workflow_run_id=workflow_run_id,
            )

            def _progress_callback(completed: int, estimated_total: int, message_text: str) -> None:
                publish_progress(
                    redis_client,
                    config,
                    run_id=run_id,
                    identity_id=identity_id,
                    user_id=user_id,
                    status="running",
                    workflow=_WORKFLOW_ID,
                    estimated_total=max(estimated_total, 1),
                    completed=completed,
                    started_at=started_at,
                    message=message_text,
                    workflow_id=_WORKFLOW_ID,
                    workflow_run_id=workflow_run_id,
                )

            try:
                database = get_database(config)
                user_database = get_user_database(config, user_id)
                crawl_result = run_crawler_4dayweek(
                    database,
                    config,
                    identity_id,
                    user_id,
                    progress_callback=_progress_callback,
                    identity_database=user_database,
                )
                _emit_enrichment_events(
                    redis_client,
                    config,
                    run_id=run_id,
                    workflow_run_id=workflow_run_id,
                    identity_id=identity_id,
                    user_id=user_id,
                    company_ids=crawl_result.new_company_ids,
                )
                finished_at = utc_timestamp()
                record_workflow_run(
                    config,
                    workflow_id=_WORKFLOW_ID,
                    run_id=run_id,
                    workflow_run_id=workflow_run_id,
                    status="completed",
                    started_at=started_at,
                    finished_at=finished_at,
                    inserted_jobs=crawl_result.inserted_count,
                    updated_jobs=crawl_result.updated_count,
                    inserted_companies=crawl_result.companies_inserted_count,
                    updated_companies=crawl_result.companies_updated_count,
                    skipped=crawl_result.skipped_count,
                    failed=len(crawl_result.failed_urls),
                )
                publish_progress(
                    redis_client,
                    config,
                    run_id=run_id,
                    identity_id=identity_id,
                    user_id=user_id,
                    status="completed",
                    workflow=_WORKFLOW_ID,
                    estimated_total=max(crawl_result.discovered_count, 1),
                    completed=crawl_result.inserted_count + crawl_result.updated_count,
                    started_at=started_at,
                    finished_at=finished_at,
                    message=(
                        f"4dayweek crawl completed: {crawl_result.inserted_count} inserted, "
                        f"{crawl_result.updated_count} updated, {crawl_result.skipped_count} skipped"
                    ),
                    workflow_id=_WORKFLOW_ID,
                    workflow_run_id=workflow_run_id,
                )
            except Exception as exc:
                logger.exception("crawler_4dayweek failed for identity %s: %s", identity_id, exc)
                finished_at = utc_timestamp()
                record_workflow_run(
                    config,
                    workflow_id=_WORKFLOW_ID,
                    run_id=run_id,
                    workflow_run_id=workflow_run_id,
                    status="failed",
                    started_at=started_at,
                    finished_at=finished_at,
                    reason="run_failed",
                )
                publish_progress(
                    redis_client,
                    config,
                    run_id=run_id,
                    identity_id=identity_id,
                    user_id=user_id,
                    status="failed",
                    workflow=_WORKFLOW_ID,
                    estimated_total=1,
                    completed=0,
                    started_at=started_at,
                    finished_at=finished_at,
                    message="4dayweek crawl failed",
                    reason="run_failed",
                    workflow_id=_WORKFLOW_ID,
                    workflow_run_id=workflow_run_id,
                )
        except Exception as exc:
            logger.warning("crawler_4dayweek worker loop error: %s", exc)
            redis_client = None
            time.sleep(2)


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(description="Run the crawler_4dayweek workflow worker")
    parser.add_argument(
        "--worker",
        action="store_true",
        required=True,
        help="Run as a long-lived Redis dispatch queue worker",
    )
    return parser


def main() -> None:
    build_parser().parse_args()
    config = CrawlerConfig.from_env()
    start_worker_metrics("crawler-4dayweek", config, [config.crawler_4dayweek_queue_name])
    worker_main(config)


if __name__ == "__main__":
    main()
