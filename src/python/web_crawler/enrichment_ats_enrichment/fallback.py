from __future__ import annotations

import logging
from datetime import datetime, timezone

import redis
from bson import ObjectId
from bson.errors import InvalidId

from src.python.common import common_pb2
from src.python.web_crawler.config import CrawlerConfig
from src.python.web_crawler.progress import utc_timestamp
from src.python.web_crawler.workflow_messages import company_discovery_event_to_json

logger = logging.getLogger(__name__)


def _cooldown_active(metadata, now: datetime) -> bool:
    if not isinstance(metadata, dict):
        return False
    value = metadata.get("next_retry_at")
    if isinstance(value, datetime):
        normalized = value if value.tzinfo is not None else value.replace(tzinfo=timezone.utc)
        return normalized > now
    return False


def enqueue_heuristic_careers_fallbacks(
    redis_client: redis.Redis | None,
    config: CrawlerConfig,
    database,
    *,
    company_ids: list[str],
    run_id: str,
    identity_id: str,
    user_id: str,
    producer_workflow_run_id: str,
) -> int:
    """Enqueue eligible static no-ATS misses onto the decoupled heuristic queue."""
    if not config.crawler_enable_heuristic_careers_fallback or redis_client is None:
        return 0
    companies = database["companies"]
    enqueued = 0
    now = datetime.now(timezone.utc)
    for company_id in company_ids:
        try:
            object_id = ObjectId(company_id)
        except (InvalidId, TypeError):
            continue
        doc = companies.find_one(
            {"_id": object_id}, {"heuristic_careers_enrichment": 1}
        )
        if not doc:
            continue
        if _cooldown_active(doc.get("heuristic_careers_enrichment"), now):
            continue
        try:
            depth = int(
                redis_client.llen(config.crawler_enrichment_heuristic_careers_queue_name)
            )
        except Exception as exc:
            logger.warning(
                "enrichment_ats_enrichment: failed to inspect heuristic queue depth: %s", exc
            )
            continue
        if depth >= config.crawler_heuristic_careers_queue_max_depth:
            logger.warning(
                "enrichment_ats_enrichment: heuristic careers queue full (%d >= %d); skipping %s",
                depth,
                config.crawler_heuristic_careers_queue_max_depth,
                company_id,
            )
            continue
        event = common_pb2.CompanyDiscoveryEvent(
            user_id=user_id,
            run_id=run_id,
            workflow_run_id=producer_workflow_run_id,
            workflow_id="enrichment_ats_enrichment",
            identity_id=identity_id,
            company_id=company_id,
            reason="no_ats_provider",
        )
        event.emitted_at.CopyFrom(utc_timestamp())
        try:
            redis_client.lpush(
                config.crawler_enrichment_heuristic_careers_queue_name,
                company_discovery_event_to_json(event),
            )
            enqueued += 1
        except Exception as exc:
            logger.warning(
                "enrichment_ats_enrichment: failed to enqueue heuristic fallback for %s: %s",
                company_id,
                exc,
            )
    return enqueued
