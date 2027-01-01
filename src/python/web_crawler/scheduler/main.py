from __future__ import annotations

import argparse
import json
import logging
import signal
import threading
import time
import uuid
from dataclasses import dataclass, field
from datetime import datetime, timedelta, timezone
from typing import Any

from bson import ObjectId
from croniter import croniter
import redis
from google.protobuf.timestamp_pb2 import Timestamp

from src.python.common import common_pb2
from src.python.web_crawler.active_runs import active_identity_key
from src.python.common.observability import counter, gauge
from src.python.web_crawler.config import CrawlerConfig
from src.python.web_crawler.metrics_helpers import start_worker_metrics
from src.python.web_crawler.redis_client import connect_redis
from src.python.web_crawler.trigger_queue import (
    canonical_queue_member,
    enqueue_scheduled_trigger,
)
from src.python.web_crawler.workflow_messages import crawl_trigger_to_json

logging.basicConfig(level=logging.DEBUG, format="%(levelname)s %(name)s: %(message)s")
logger = logging.getLogger(__name__)

GLOBAL_DATABASE_NAME = "cover_letter_global"
GLOBAL_SETTINGS_COLLECTION = "global_settings"
GLOBAL_SETTINGS_ID = "crawler_scheduler"
USER_DATABASE_PREFIX = "cover_letter_"
SCHEDULED_RUN_RETRIES = 3

schedulerTicks = counter("coverletter_scheduler_ticks_total", "Crawler scheduler ticks by status.")
schedulerEnqueued = counter("coverletter_scheduler_triggers_enqueued_total", "Crawl triggers enqueued by the scheduler.")
schedulerSkipped = counter("coverletter_scheduler_triggers_skipped_total", "Crawler candidates skipped by reason.")
schedulerErrors = counter("coverletter_scheduler_tick_errors_total", "Crawler scheduler tick errors.")
schedulerHeartbeatGauge = gauge("coverletter_scheduler_heartbeat_timestamp_seconds", "Unix timestamp of the last crawler scheduler heartbeat.")
schedulerLastTickGauge = gauge("coverletter_scheduler_last_tick_timestamp_seconds", "Unix timestamp of the last crawler scheduler tick.")
schedulerLastEnqueuedGauge = gauge("coverletter_scheduler_last_tick_enqueued", "Triggers enqueued in the last scheduler tick.")
schedulerLastErrorsGauge = gauge("coverletter_scheduler_last_tick_errors", "Errors recorded in the last scheduler tick.")

SUMMARY_FIELDS = (
    "scanned_databases",
    "scanned_identities",
    "enqueued",
    "skipped_disabled",
    "skipped_no_roles",
    "skipped_already_running",
    "skipped_already_queued",
    "skipped_queue_full",
    "skipped_invalid",
    "errors",
)


@dataclass
class SchedulerStatus:
    env_enabled: bool
    admin_enabled: bool
    cron: str
    running: bool = False
    heartbeat_at: datetime | None = None
    next_tick_at: datetime | None = None
    last_tick_at: datetime | None = None
    last_tick_summary: dict[str, Any] | None = None
    extra: dict[str, Any] = field(default_factory=dict)

    def effective_enabled(self) -> bool:
        return self.env_enabled and self.admin_enabled

    def to_dict(self) -> dict[str, Any]:
        return {
            "env_enabled": self.env_enabled,
            "admin_enabled": self.admin_enabled,
            "effective_enabled": self.effective_enabled(),
            "cron": self.cron,
            "running": self.running,
            "heartbeat_at": timestamp_dict(self.heartbeat_at),
            "next_tick_at": timestamp_dict(self.next_tick_at),
            "last_tick_at": timestamp_dict(self.last_tick_at),
            "last_tick_summary": self.last_tick_summary,
        }


def utc_now() -> datetime:
    return datetime.now(timezone.utc)


def timestamp_dict(value: datetime | None) -> dict[str, int] | None:
    if value is None:
        return None
    utc = value.astimezone(timezone.utc)
    seconds = int(utc.timestamp())
    nanos = utc.microsecond * 1000
    return {"seconds": seconds, "nanos": nanos}


def validate_scheduler_config(config: CrawlerConfig) -> None:
    cron = (config.crawler_scheduler_cron or "").strip()
    if not cron or len(cron.split()) != 5 or not croniter.is_valid(cron):
        raise ValueError(f"invalid CRAWLER_SCHEDULER_CRON: {config.crawler_scheduler_cron!r}")
    for name, value in (
        ("CRAWLER_SCHEDULER_SCAN_BATCH_SIZE", config.crawler_scheduler_scan_batch_size),
        ("CRAWLER_SCHEDULER_DB_TIMEOUT_SECONDS", config.crawler_scheduler_db_timeout_seconds),
        ("CRAWLER_SCHEDULER_HEARTBEAT_INTERVAL_SECONDS", config.crawler_scheduler_heartbeat_interval_seconds),
    ):
        if int(value) <= 0:
            raise ValueError(f"{name} must be positive")


def compute_next_tick(cron: str, after: datetime) -> datetime:
    if after.tzinfo is None:
        after = after.replace(tzinfo=timezone.utc)
    after_utc = after.astimezone(timezone.utc)
    nxt = croniter(cron, after_utc).get_next(datetime)
    if nxt.tzinfo is None:
        nxt = nxt.replace(tzinfo=timezone.utc)
    return nxt.astimezone(timezone.utc)


def summary(status: str, **counts: int) -> dict[str, Any]:
    result: dict[str, Any] = {"status": status}
    for field_name in SUMMARY_FIELDS:
        result[field_name] = int(counts.get(field_name, 0))
    return result


def status_ttl(config: CrawlerConfig) -> int:
    return max(1, int(config.crawler_scheduler_heartbeat_interval_seconds)) * 3


def publish_status(redis_client: redis.Redis, config: CrawlerConfig, status_obj: SchedulerStatus) -> None:
    try:
        status_obj.heartbeat_at = utc_now()
        schedulerHeartbeatGauge.set({}, float(status_obj.heartbeat_at.timestamp()))
        redis_client.set(
            config.crawler_scheduler_status_key,
            json.dumps(status_obj.to_dict(), separators=(",", ":")),
            ex=status_ttl(config),
        )
    except Exception as exc:
        logger.warning("failed to publish crawler scheduler status: %s", exc)


def record_scheduler_tick(result: dict[str, Any]) -> None:
    try:
        status = str(result.get("status") or "unknown")
        schedulerTicks.inc({"status": status})
        schedulerEnqueued.inc({}, float(result.get("enqueued", 0) or 0))
        errors = float(result.get("errors", 0) or 0)
        schedulerErrors.inc({}, errors)
        for field_name in (
            "skipped_disabled",
            "skipped_no_roles",
            "skipped_already_running",
            "skipped_already_queued",
            "skipped_queue_full",
            "skipped_invalid",
        ):
            value = float(result.get(field_name, 0) or 0)
            if value:
                schedulerSkipped.inc({"reason": field_name.removeprefix("skipped_")}, value)
        now = utc_now().timestamp()
        schedulerLastTickGauge.set({}, now)
        schedulerLastEnqueuedGauge.set({}, float(result.get("enqueued", 0) or 0))
        schedulerLastErrorsGauge.set({}, errors)
    except Exception:
        pass


def load_global_admin_enabled(mongo_client, config: CrawlerConfig) -> bool:
    global_db = config.db_name or GLOBAL_DATABASE_NAME
    document = mongo_client[global_db][GLOBAL_SETTINGS_COLLECTION].find_one(
        {"_id": GLOBAL_SETTINGS_ID}
    )
    if not document:
        return True
    if "scheduled_crawl_enabled" not in document:
        return True
    return document.get("scheduled_crawl_enabled") is not False


def enumerate_user_databases(mongo_client, config: CrawlerConfig) -> list[tuple[str, str]]:
    names = list(mongo_client.list_database_names())
    excluded = {GLOBAL_DATABASE_NAME, config.db_name, USER_DATABASE_PREFIX}
    eligible: list[tuple[str, str]] = []
    for name in sorted(names):
        if not isinstance(name, str) or name in excluded:
            continue
        if not name.startswith(USER_DATABASE_PREFIX):
            continue
        user_id = name[len(USER_DATABASE_PREFIX) :]
        if not user_id:
            continue
        eligible.append((name, user_id))
    return eligible


def _identity_id_hex(document: dict[str, Any]) -> str | None:
    value = document.get("_id")
    if value is None:
        return None
    text = str(value).strip()
    if not text or not ObjectId.is_valid(text):
        return None
    return str(ObjectId(text))


def _has_roles(document: dict[str, Any]) -> bool:
    roles = document.get("roles")
    if not isinstance(roles, list) or not roles:
        return False
    return any(isinstance(role, str) and role.strip() for role in roles)


def _timestamp_now(now: datetime) -> Timestamp:
    ts = Timestamp()
    ts.FromDatetime(now.astimezone(timezone.utc))
    return ts


def _enqueue_with_retry(
    redis_client: redis.Redis,
    config: CrawlerConfig,
    payload,
    *,
    sleep_fn=time.sleep,
):
    last_error: Exception | None = None
    for attempt in range(SCHEDULED_RUN_RETRIES):
        try:
            return enqueue_scheduled_trigger(
                redis_client,
                config.crawler_trigger_queue_name,
                payload,
                max_depth=config.crawler_trigger_queue_max_depth,
            )
        except Exception as exc:
            last_error = exc
            if attempt + 1 < SCHEDULED_RUN_RETRIES:
                sleep_fn(0.25 * (2**attempt))
    assert last_error is not None
    raise last_error


def run_tick(
    config: CrawlerConfig,
    mongo_client,
    redis_client: redis.Redis,
    status_obj: SchedulerStatus,
    *,
    now: datetime | None = None,
    sleep_fn=time.sleep,
) -> dict[str, Any]:
    tick_now = (now or utc_now()).astimezone(timezone.utc)
    status_obj.running = False
    status_obj.last_tick_at = tick_now

    if not config.crawler_scheduler_enabled:
        result = summary("skipped_env_disabled")
        status_obj.last_tick_summary = result
        logger.info("crawler scheduler tick skipped: env_disabled")
        return result

    try:
        admin_enabled = load_global_admin_enabled(mongo_client, config)
    except Exception as exc:
        logger.warning("crawler scheduler failed to read global setting: %s", exc)
        result = summary("failed", errors=1)
        status_obj.last_tick_summary = result
        return result

    status_obj.admin_enabled = admin_enabled
    if not admin_enabled:
        result = summary("skipped_global_disabled")
        status_obj.last_tick_summary = result
        logger.info("crawler scheduler tick skipped: global_disabled")
        return result

    status_obj.running = True
    counts = {field_name: 0 for field_name in SUMMARY_FIELDS}
    try:
        databases = enumerate_user_databases(mongo_client, config)
    except Exception as exc:
        logger.warning("crawler scheduler failed to enumerate databases: %s", exc)
        counts["errors"] += 1
        result = summary("failed", **counts)
        status_obj.last_tick_summary = result
        status_obj.running = False
        return result

    tick_timestamp = _timestamp_now(tick_now)
    for db_name, user_id in databases:
        counts["scanned_databases"] += 1
        try:
            identities = mongo_client[db_name][
                "identities"
            ].find(
                {},
                {},
                batch_size=int(config.crawler_scheduler_scan_batch_size),
                max_time_ms=int(config.crawler_scheduler_db_timeout_seconds) * 1000,
            )
            for document in identities:
                counts["scanned_identities"] += 1
                if not isinstance(document, dict):
                    counts["skipped_invalid"] += 1
                    logger.warning("crawler scheduler skipping invalid identity in %s", db_name)
                    continue
                identity_id = _identity_id_hex(document)
                if identity_id is None:
                    counts["skipped_invalid"] += 1
                    logger.warning("crawler scheduler skipping identity without valid _id in %s", db_name)
                    continue
                if not _has_roles(document):
                    counts["skipped_no_roles"] += 1
                    logger.info(
                        "crawler scheduler skip identity identity_id=%s reason=no_roles",
                        identity_id,
                    )
                    continue
                if document.get("scheduled_crawl_enabled") is False:
                    counts["skipped_disabled"] += 1
                    logger.info(
                        "crawler scheduler skip identity identity_id=%s reason=disabled",
                        identity_id,
                    )
                    continue
                if redis_client.exists(active_identity_key(identity_id)):
                    counts["skipped_already_running"] += 1
                    logger.info(
                        "crawler scheduler skip identity identity_id=%s reason=already_running",
                        identity_id,
                    )
                    continue
                member = canonical_queue_member(identity_id, user_id)
                if redis_client.zscore(config.crawler_trigger_queue_name, member) is not None:
                    counts["skipped_already_queued"] += 1
                    logger.info(
                        "crawler scheduler skip identity identity_id=%s reason=already_queued",
                        identity_id,
                    )
                    continue

                run_id = uuid.uuid4().hex
                payload = common_pb2.CrawlTriggerQueuePayload(
                    user_id=user_id,
                    run_id=run_id,
                    identity_id=identity_id,
                    trigger_source="scheduled",
                )
                payload.requested_at.CopyFrom(tick_timestamp)
                try:
                    outcome = _enqueue_with_retry(
                        redis_client,
                        config,
                        payload,
                        sleep_fn=sleep_fn,
                    )
                except Exception as exc:
                    counts["errors"] += 1
                    logger.warning(
                        "crawler scheduler failed to enqueue user_id=%s identity_id=%s run_id=%s: %s",
                        user_id,
                        identity_id,
                        run_id,
                        exc,
                    )
                    continue
                if outcome is True or outcome == "enqueued":
                    counts["enqueued"] += 1
                    logger.info(
                        "crawler scheduler enqueued user_id=%s identity_id=%s run_id=%s",
                        user_id,
                        identity_id,
                        run_id,
                    )
                elif outcome == "queue_full":
                    counts["skipped_queue_full"] += 1
                    logger.warning(
                        "crawler scheduler skip identity identity_id=%s reason=queue_full",
                        identity_id,
                    )
                else:
                    counts["skipped_already_queued"] += 1
                    logger.info(
                        "crawler scheduler skip identity identity_id=%s reason=already_queued",
                        identity_id,
                    )
        except Exception as exc:
            counts["errors"] += 1
            logger.warning("crawler scheduler failed scanning database %s: %s", db_name, exc)
            continue

    result = summary("completed", **counts)
    status_obj.last_tick_summary = result
    status_obj.running = False
    logger.info("crawler scheduler tick completed summary=%s", result)
    return result


def _build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(description="Scheduled crawl trigger producer")
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--worker", action="store_true", help="Run the UTC cron loop")
    mode.add_argument("--once", action="store_true", help="Run one evaluation tick and exit")
    return parser


def _initial_admin_enabled(config: CrawlerConfig, mongo_client) -> bool:
    try:
        return load_global_admin_enabled(mongo_client, config)
    except Exception as exc:
        logger.warning("crawler scheduler could not read initial global setting: %s", exc)
        return True


def _run_once(config: CrawlerConfig, mongo_client, redis_client: redis.Redis) -> int:
    now = utc_now()
    status_obj = SchedulerStatus(
        env_enabled=config.crawler_scheduler_enabled,
        admin_enabled=_initial_admin_enabled(config, mongo_client),
        cron=config.crawler_scheduler_cron.strip(),
        next_tick_at=compute_next_tick(config.crawler_scheduler_cron, now),
    )
    result = run_tick(config, mongo_client, redis_client, status_obj, now=now)
    record_scheduler_tick(result)
    publish_status(redis_client, config, status_obj)
    return 1 if result["status"] == "failed" or int(result.get("errors", 0)) > 0 else 0


def _run_worker(config: CrawlerConfig, mongo_client, redis_client: redis.Redis) -> int:
    stop_event = threading.Event()

    def _handle_signal(signum, _frame):
        logger.info("crawler scheduler received signal %s, shutting down", signum)
        stop_event.set()

    previous_handlers: dict[int, Any] = {}
    for sig in (signal.SIGINT, signal.SIGTERM):
        try:
            previous_handlers[sig] = signal.signal(sig, _handle_signal)
        except ValueError:
            pass

    try:
        heartbeat_interval = int(config.crawler_scheduler_heartbeat_interval_seconds)
        now = utc_now()
        status_obj = SchedulerStatus(
            env_enabled=config.crawler_scheduler_enabled,
            admin_enabled=_initial_admin_enabled(config, mongo_client),
            cron=config.crawler_scheduler_cron.strip(),
            next_tick_at=compute_next_tick(config.crawler_scheduler_cron, now),
        )
        publish_status(redis_client, config, status_obj)
        logger.info(
            "crawler scheduler started env_enabled=%s cron=%s next_tick_at=%s",
            status_obj.env_enabled,
            status_obj.cron,
            status_obj.next_tick_at.isoformat(),
        )

        last_heartbeat = time.monotonic()
        while not stop_event.is_set():
            now = utc_now()
            if now >= status_obj.next_tick_at:
                tick_boundary = status_obj.next_tick_at
                logger.info("crawler scheduler cron tick starting at %s", tick_boundary.isoformat())
                status_obj.running = True
                publish_status(redis_client, config, status_obj)
                try:
                    tick_result = run_tick(
                        config,
                        mongo_client,
                        redis_client,
                        status_obj,
                        now=tick_boundary,
                    )
                except Exception as exc:
                    logger.exception("crawler scheduler tick failed: %s", exc)
                    status_obj.running = False
                    tick_result = summary("failed", errors=1)
                    status_obj.last_tick_summary = tick_result
                record_scheduler_tick(tick_result)
                now_after = utc_now()
                status_obj.running = False
                status_obj.next_tick_at = compute_next_tick(
                    config.crawler_scheduler_cron,
                    max(tick_boundary, now_after),
                )
                publish_status(redis_client, config, status_obj)
                last_heartbeat = time.monotonic()
                continue

            now = utc_now()
            seconds_until_tick = max(0.0, (status_obj.next_tick_at - now).total_seconds())
            since_heartbeat = time.monotonic() - last_heartbeat
            seconds_until_heartbeat = max(0.0, heartbeat_interval - since_heartbeat)
            wait_seconds = min(seconds_until_tick, seconds_until_heartbeat, 1.0)
            if wait_seconds > 0:
                stop_event.wait(wait_seconds)
            if stop_event.is_set():
                break
            if time.monotonic() - last_heartbeat >= heartbeat_interval:
                publish_status(redis_client, config, status_obj)
                last_heartbeat = time.monotonic()
        return 0
    finally:
        for sig, handler in previous_handlers.items():
            try:
                signal.signal(sig, handler)
            except ValueError:
                pass


def main(argv: list[str] | None = None) -> int:
    args = _build_parser().parse_args(argv)
    try:
        config = CrawlerConfig.from_env()
        validate_scheduler_config(config)
    except Exception as exc:
        logger.error("invalid crawler scheduler configuration: %s", exc)
        return 2

    from src.python.web_crawler.db import get_client

    mongo_client = get_client(config)
    redis_client: redis.Redis | None = None
    try:
        redis_client = connect_redis(config, decode_responses=True)
        try:
            redis_client.ping()
        except Exception as exc:
            logger.warning("crawler scheduler redis connection check failed: %s", exc)
        start_worker_metrics(
            "crawler-scheduler",
            config,
            [config.crawler_trigger_queue_name],
            zset_queues=[config.crawler_trigger_queue_name],
        )
        if args.once:
            return _run_once(config, mongo_client, redis_client)
        return _run_worker(config, mongo_client, redis_client)
    except Exception as exc:
        logger.exception("crawler scheduler fatal error: %s", exc)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
