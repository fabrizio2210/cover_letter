from __future__ import annotations

from typing import Callable, Iterable

from src.python.common.observability import (
    make_redis_queue_collector,
    start_metrics_server,
)
from src.python.web_crawler.config import CrawlerConfig
from src.python.web_crawler.redis_client import connect_redis


def start_worker_metrics(
    service: str,
    config: CrawlerConfig,
    queues: Iterable[str],
    *,
    zset_queues: Iterable[str] = (),
    extra_collector: Callable[[object], None] | None = None,
    extra_collectors: Iterable[Callable[[], None]] = (),
    readiness: Callable[[], dict[str, bool]] | None = None,
):
    """Start the internal metrics/health server for a crawler worker.

    Queue depth is collected lazily at scrape time using a short-lived Redis
    client managed by the observability collector.
    """

    def client_factory():
        client = connect_redis(config)
        return client

    collector = make_redis_queue_collector(
        client_factory,
        queues,
        zset_queues=zset_queues,
        extra_collector=extra_collector,
    )
    collectors = [collector]
    collectors.extend(collector_fn for collector_fn in extra_collectors if collector_fn)
    return start_metrics_server(
        service,
        readiness=readiness,
        collectors=collectors,
        logger=None,
    )
