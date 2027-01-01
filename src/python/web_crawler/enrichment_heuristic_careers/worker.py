from __future__ import annotations

import argparse
import json
import logging
import threading
import time
import uuid
from typing import Callable, cast

import redis

from src.python.common import common_pb2
from src.python.common.observability import counter, gauge, histogram
from src.python.web_crawler.config import CrawlerConfig
from src.python.web_crawler.db import get_client, get_database
from src.python.web_crawler.enrichment_heuristic_careers.link_scorer import (
    HeuristicModelError,
    build_link_scorer,
)
from src.python.web_crawler.enrichment_heuristic_careers.workflow import (
    WORKFLOW_ID,
    run_enrichment_heuristic_careers,
)
from src.python.web_crawler.metrics_helpers import start_worker_metrics
from src.python.web_crawler.progress import publish_progress, utc_timestamp
from src.python.web_crawler.redis_client import connect_redis
from src.python.web_crawler.sources.ats_detector import (
    ATS_PROVIDERS,
    UNSUPPORTED_ATS_VENDORS,
)
from src.python.web_crawler.workflow_messages import (
    parse_company_discovery_event,
    workflow_dispatch_to_json,
)

logging.basicConfig(level=logging.DEBUG, format="%(levelname)s %(name)s: %(message)s")
logger = logging.getLogger(__name__)

companiesProcessed = counter(
    "coverletter_heuristic_careers_companies_total",
    "Companies processed by the heuristic careers worker.",
)
pagesFetched = histogram(
    "coverletter_heuristic_careers_pages_fetched",
    "HTTP pages fetched per company by heuristic careers discovery.",
)
queueOldestAge = gauge(
    "coverletter_heuristic_careers_queue_oldest_age_seconds",
    "Age in seconds of the oldest pending heuristic careers event.",
)
vendorHints = gauge(
    "coverletter_heuristic_careers_vendor_hints",
    "Companies whose latest heuristic result contains a vendor hint.",
)
vendorHintsTotal = gauge(
    "coverletter_heuristic_careers_vendor_hints_total",
    "Companies whose latest heuristic result contains any vendor hint.",
)


class VendorHintMetricsCollector:
    """Expose a periodically refreshed MongoDB snapshot of vendor hints."""

    _KNOWN_VENDORS = tuple(sorted({*ATS_PROVIDERS, *UNSUPPORTED_ATS_VENDORS}))

    def __init__(
        self,
        config: CrawlerConfig,
        *,
        database_factory: Callable[[], object] | None = None,
        monotonic: Callable[[], float] = time.monotonic,
        refresh_interval_seconds: float = 30.0,
    ):
        self._config = config
        self._database_factory = database_factory
        self._monotonic = monotonic
        self._refresh_interval_seconds = refresh_interval_seconds
        self._lock = threading.Lock()
        self._client = None
        self._last_refresh: float | None = None

    def _database(self):
        if self._database_factory is not None:
            return self._database_factory()
        if self._client is None:
            self._client = get_client(self._config)
        return self._client[self._config.db_name]

    def _reset_client(self) -> None:
        if self._client is not None:
            try:
                self._client.close()
            except Exception:
                pass
            self._client = None

    def _refresh(self) -> None:
        database = self._database()
        rows = list(
            database["companies"].aggregate(
                [
                    {
                        "$match": {
                            "heuristic_careers_enrichment.detected_vendor": {
                                "$nin": ["", None]
                            }
                        }
                    },
                    {
                        "$group": {
                            "_id": "$heuristic_careers_enrichment.detected_vendor",
                            "count": {"$sum": 1},
                        }
                    },
                ]
            )
        )
        counts = {vendor: 0 for vendor in self._KNOWN_VENDORS}
        other = 0
        total = 0
        for row in rows:
            vendor = str(row.get("_id") or "").strip().casefold()
            count = int(row.get("count") or 0)
            if count <= 0:
                continue
            total += count
            if vendor in counts:
                counts[vendor] += count
            else:
                other += count
        for vendor, count in counts.items():
            kind = "supported" if vendor in ATS_PROVIDERS else "unsupported"
            vendorHints.set({"kind": kind, "vendor": vendor}, count)
        vendorHints.set({"kind": "unsupported", "vendor": "other"}, other)
        vendorHintsTotal.set({}, total)

    def collect(self) -> None:
        now = self._monotonic()
        if (
            self._last_refresh is not None
            and now - self._last_refresh < self._refresh_interval_seconds
        ):
            return
        with self._lock:
            now = self._monotonic()
            if (
                self._last_refresh is not None
                and now - self._last_refresh < self._refresh_interval_seconds
            ):
                return
            try:
                self._refresh()
                self._last_refresh = now
            except Exception as exc:
                self._reset_client()
                logger.warning(
                    "enrichment_heuristic_careers: failed to refresh vendor hint metrics: %s",
                    exc,
                )


def _make_queue_age_collector(queue_name: str):
    def collect(client) -> None:
        try:
            raw = client.lindex(queue_name, -1)
            if not raw:
                queueOldestAge.set({"queue": queue_name}, 0)
                return
            payload = json.loads(raw)
            emitted = payload.get("emitted_at") or {}
            seconds = float(emitted.get("seconds") or 0)
            if seconds <= 0:
                queueOldestAge.set({"queue": queue_name}, 0)
                return
            queueOldestAge.set(
                {"queue": queue_name}, max(0.0, time.time() - seconds)
            )
        except Exception:
            # Scrape failures must not break the shared dependency collector.
            queueOldestAge.set({"queue": queue_name}, 0)

    return collect


def _new_workflow_run_id() -> str:
    return uuid.uuid4().hex


def _connect_redis(config: CrawlerConfig) -> redis.Redis:
    client = connect_redis(config, decode_responses=True)
    client.ping()
    return client


def _dispatch_ats_job_extraction(
    redis_client: redis.Redis,
    config: CrawlerConfig,
    *,
    run_id: str,
    identity_id: str,
    user_id: str,
    company_id: str,
    ats_provider: str,
    ats_slug: str,
) -> bool:
    message = common_pb2.WorkflowDispatchMessage(
        user_id=user_id,
        run_id=run_id,
        workflow_run_id=_new_workflow_run_id(),
        workflow_id="crawler_ats_job_extraction",
        identity_id=identity_id,
        company_id=company_id,
        ats_provider=ats_provider,
        ats_slug=ats_slug,
        trigger_kind="company_enriched",
        attempt=1,
    )
    message.dispatched_at.CopyFrom(utc_timestamp())
    try:
        redis_client.lpush(
            config.crawler_ats_job_extraction_queue_name,
            workflow_dispatch_to_json(message),
        )
        return True
    except Exception as exc:
        logger.warning(
            "enrichment_heuristic_careers: failed to dispatch ats_job_extraction for %s: %s",
            company_id,
            exc,
        )
        return False


def _process_event(
    redis_client: redis.Redis,
    config: CrawlerConfig,
    scorer,
    *,
    event,
) -> None:
    run_id = event.run_id.strip()
    workflow_run_id = _new_workflow_run_id()
    identity_id = event.identity_id.strip()
    company_id = event.company_id.strip()
    user_id = event.user_id.strip()
    if not identity_id or not company_id or not user_id:
        logger.warning(
            "enrichment_heuristic_careers: company discovery event missing identity_id, company_id, or user_id"
        )
        return

    started_at = utc_timestamp()
    publish_progress(
        redis_client,
        config,
        run_id=run_id,
        workflow_run_id=workflow_run_id,
        workflow_id=WORKFLOW_ID,
        identity_id=identity_id,
        user_id=user_id,
        status="running",
        workflow=WORKFLOW_ID,
        estimated_total=1,
        completed=0,
        started_at=started_at,
        message="Searching for company careers page",
    )

    try:
        result = run_enrichment_heuristic_careers(
            get_database(config),
            config,
            company_id,
            scorer=scorer,
        )
        outcome = "skipped" if result.skipped else result.outcome
        companiesProcessed.inc({"outcome": outcome})
        if result.pages_visited:
            pagesFetched.observe(result.pages_visited)

        if result.outcome == "ats_found" and result.ats_provider and result.ats_slug:
            _dispatch_ats_job_extraction(
                redis_client,
                config,
                run_id=run_id,
                identity_id=identity_id,
                user_id=user_id,
                company_id=company_id,
                ats_provider=result.ats_provider,
                ats_slug=result.ats_slug,
            )

        publish_progress(
            redis_client,
            config,
            run_id=run_id,
            workflow_run_id=workflow_run_id,
            workflow_id=WORKFLOW_ID,
            identity_id=identity_id,
            user_id=user_id,
            status="completed",
            workflow=WORKFLOW_ID,
            estimated_total=1,
            completed=1,
            started_at=started_at,
            finished_at=utc_timestamp(),
            message=f"Heuristic careers discovery completed: {outcome}",
        )
    except Exception as exc:
        logger.exception(
            "enrichment_heuristic_careers: processing failed for company %s", company_id
        )
        companiesProcessed.inc({"outcome": "failed"})
        publish_progress(
            redis_client,
            config,
            run_id=run_id,
            workflow_run_id=workflow_run_id,
            workflow_id=WORKFLOW_ID,
            identity_id=identity_id,
            user_id=user_id,
            status="failed",
            workflow=WORKFLOW_ID,
            estimated_total=1,
            completed=0,
            started_at=started_at,
            finished_at=utc_timestamp(),
            message="Heuristic careers discovery failed",
            reason=str(exc)[:300],
        )


def worker_main(config: CrawlerConfig) -> None:
    # Fail before consuming queue messages when production model artifacts are missing.
    scorer = build_link_scorer(config)
    redis_client: redis.Redis | None = None

    while True:
        try:
            if redis_client is None:
                redis_client = _connect_redis(config)
                logger.info(
                    "enrichment_heuristic_careers connected to redis at %s:%s",
                    config.redis_host,
                    config.redis_port,
                )
            queue_item = cast(
                tuple[str, str] | None,
                redis_client.blpop(
                    [config.crawler_enrichment_heuristic_careers_queue_name], timeout=30
                ),
            )
            if not queue_item:
                continue
            _, raw_payload = queue_item
            try:
                event = parse_company_discovery_event(raw_payload)
            except Exception as exc:
                logger.warning(
                    "enrichment_heuristic_careers: invalid company discovery event payload: %s",
                    exc,
                )
                continue
            _process_event(redis_client, config, scorer, event=event)
        except redis.RedisError as exc:
            logger.warning("enrichment_heuristic_careers: redis connection lost: %s", exc)
            redis_client = None
            time.sleep(2)
        except Exception:
            logger.exception("enrichment_heuristic_careers: unexpected worker error")
            time.sleep(2)


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(description="enrichment_heuristic_careers worker")
    parser.add_argument("--worker", action="store_true", help="Run the queue worker")
    return parser


def main(argv: list[str] | None = None) -> int:
    args = build_parser().parse_args(argv)
    if not args.worker:
        build_parser().print_help()
        return 1
    config = CrawlerConfig.from_env()
    vendor_hint_collector = VendorHintMetricsCollector(config)
    start_worker_metrics(
        "enrichment-heuristic-careers",
        config,
        [config.crawler_enrichment_heuristic_careers_queue_name],
        extra_collector=_make_queue_age_collector(
            config.crawler_enrichment_heuristic_careers_queue_name
        ),
        extra_collectors=[vendor_hint_collector.collect],
    )
    try:
        worker_main(config)
    except HeuristicModelError as exc:
        logger.error("enrichment_heuristic_careers startup failed: %s", exc)
        return 2
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
