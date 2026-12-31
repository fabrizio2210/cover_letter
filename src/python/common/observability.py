"""Lightweight Prometheus text exposition and internal health server.

The module intentionally has no third-party dependencies so every Python
service image can expose the same metrics contract without a heavy runtime.
"""
from __future__ import annotations

import json
import os
import resource
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Callable, Iterable

DEFAULT_BUCKETS = (
    0.005,
    0.01,
    0.025,
    0.05,
    0.1,
    0.25,
    0.5,
    1.0,
    2.5,
    5.0,
    10.0,
    30.0,
    60.0,
    120.0,
    300.0,
)

_LOCK = threading.RLock()
_SERVICE = ""
_START_TIME = time.time()
_HEARTBEAT = time.time()
_SERVER_STARTED = False
_READY = True


def init(service: str | None = None) -> "Registry":
    global _SERVICE
    with _LOCK:
        if service:
            _SERVICE = service
        elif not _SERVICE:
            _SERVICE = os.environ.get("SERVICE_NAME", "").strip() or "coverletter"
        return REGISTRY


def touch_heartbeat() -> None:
    global _HEARTBEAT
    _HEARTBEAT = time.time()


def _service_name() -> str:
    global _SERVICE
    if not _SERVICE:
        _SERVICE = os.environ.get("SERVICE_NAME", "").strip() or "coverletter"
    return _SERVICE


def _canonical_labels(labels: dict[str, str] | None) -> str:
    if not labels:
        return ""
    return ",".join(f"{k}={labels[k]}" for k in sorted(labels))


def _escape_label(value: object) -> str:
    return str(value).replace("\\", "\\\\").replace("\n", "\\n").replace('"', '\\"')


def _format_labels(labels: dict[str, str] | None) -> str:
    if not labels:
        return ""
    parts = [f'{k}="{_escape_label(labels[k])}"' for k in sorted(labels)]
    return "{" + ",".join(parts) + "}"


def _format_value(value: float) -> str:
    if value == int(value):
        return str(int(value))
    return repr(float(value))


class Counter:
    def __init__(self, name: str, help_text: str):
        self.name = name
        self.help = help_text
        self._lock = threading.Lock()
        self._values: dict[str, tuple[dict[str, str] | None, float]] = {}

    def inc(self, labels: dict[str, str] | None = None, value: float = 1.0) -> None:
        key = _canonical_labels(labels)
        with self._lock:
            existing = self._values.get(key)
            current = existing[1] if existing else 0.0
            self._values[key] = (dict(labels) if labels else None, current + float(value))

    def value(self, labels: dict[str, str] | None = None) -> float:
        key = _canonical_labels(labels)
        with self._lock:
            existing = self._values.get(key)
            return existing[1] if existing else 0.0

    def render(self, service: str) -> list[str]:
        lines = [f"# HELP {self.name} {self.help}", f"# TYPE {self.name} counter"]
        with self._lock:
            rows = list(self._values.values())
        rows.sort(key=lambda row: _canonical_labels(_with_service(row[0], service)))
        for labels, value in rows:
            lines.append(f"{self.name}{_format_labels(_with_service(labels, service))} {_format_value(value)}")
        return lines


class Gauge:
    def __init__(self, name: str, help_text: str):
        self.name = name
        self.help = help_text
        self._lock = threading.Lock()
        self._values: dict[str, tuple[dict[str, str] | None, float]] = {}

    def set(self, labels: dict[str, str] | None = None, value: float = 0.0) -> None:
        key = _canonical_labels(labels)
        with self._lock:
            self._values[key] = (dict(labels) if labels else None, float(value))

    def add(self, labels: dict[str, str] | None = None, delta: float = 1.0) -> None:
        key = _canonical_labels(labels)
        with self._lock:
            existing = self._values.get(key)
            current = existing[1] if existing else 0.0
            self._values[key] = (dict(labels) if labels else None, current + float(delta))

    def value(self, labels: dict[str, str] | None = None) -> float | None:
        key = _canonical_labels(labels)
        with self._lock:
            existing = self._values.get(key)
            return existing[1] if existing else None

    def render(self, service: str) -> list[str]:
        lines = [f"# HELP {self.name} {self.help}", f"# TYPE {self.name} gauge"]
        with self._lock:
            rows = list(self._values.values())
        rows.sort(key=lambda row: _canonical_labels(_with_service(row[0], service)))
        for labels, value in rows:
            lines.append(f"{self.name}{_format_labels(_with_service(labels, service))} {_format_value(value)}")
        return lines


class Histogram:
    def __init__(self, name: str, help_text: str, buckets: Iterable[float] = DEFAULT_BUCKETS):
        self.name = name
        self.help = help_text
        self.buckets = tuple(sorted(float(b) for b in buckets))
        self._lock = threading.Lock()
        self._values: dict[str, tuple[dict[str, str] | None, list[int], float, int]] = {}

    def observe(self, value: float, labels: dict[str, str] | None = None) -> None:
        key = _canonical_labels(labels)
        value = float(value)
        with self._lock:
            existing = self._values.get(key)
            if existing is None:
                counts = [0] * (len(self.buckets) + 1)
                labels_copy = dict(labels) if labels else None
                total_sum = 0.0
                count = 0
            else:
                labels_copy, counts, total_sum, count = existing
                counts = list(counts)
            for index, upper in enumerate(self.buckets):
                if value <= upper:
                    counts[index] += 1
            counts[len(self.buckets)] += 1
            self._values[key] = (labels_copy, counts, total_sum + value, count + 1)

    def render(self, service: str) -> list[str]:
        lines = [f"# HELP {self.name} {self.help}", f"# TYPE {self.name} histogram"]
        with self._lock:
            rows = list(self._values.items())
        rows.sort(key=lambda item: _canonical_labels(_with_service(item[1][0], service)))
        for _, (labels, counts, total_sum, count) in rows:
            base_labels = _with_service(labels, service)
            for index, upper in enumerate(self.buckets):
                bucket_labels = dict(base_labels)
                bucket_labels["le"] = _format_value(upper)
                lines.append(
                    f"{self.name}_bucket{_format_labels(bucket_labels)} {counts[index]}"
                )
            inf_labels = dict(base_labels)
            inf_labels["le"] = "+Inf"
            lines.append(f"{self.name}_bucket{_format_labels(inf_labels)} {count}")
            lines.append(f"{self.name}_sum{_format_labels(base_labels)} {_format_value(total_sum)}")
            lines.append(f"{self.name}_count{_format_labels(base_labels)} {count}")
        return lines


def _with_service(labels: dict[str, str] | None, service: str) -> dict[str, str]:
    result = dict(labels) if labels else {}
    result.setdefault("service", service)
    return result


class Registry:
    def __init__(self):
        self._lock = threading.RLock()
        self._counters: dict[str, Counter] = {}
        self._gauges: dict[str, Gauge] = {}
        self._histograms: dict[str, Histogram] = {}
        self._collectors: list[Callable[[], None]] = []

    def counter(self, name: str, help_text: str) -> Counter:
        with self._lock:
            existing = self._counters.get(name)
            if existing is None:
                existing = Counter(name, help_text)
                self._counters[name] = existing
            return existing

    def gauge(self, name: str, help_text: str) -> Gauge:
        with self._lock:
            existing = self._gauges.get(name)
            if existing is None:
                existing = Gauge(name, help_text)
                self._gauges[name] = existing
            return existing

    def histogram(
        self, name: str, help_text: str, buckets: Iterable[float] = DEFAULT_BUCKETS
    ) -> Histogram:
        with self._lock:
            existing = self._histograms.get(name)
            if existing is None:
                existing = Histogram(name, help_text, buckets)
                self._histograms[name] = existing
            return existing

    def add_collector(self, collector: Callable[[], None]) -> None:
        with self._lock:
            self._collectors.append(collector)

    def render(self) -> str:
        service = _service_name()
        with self._lock:
            collectors = list(self._collectors)
            counters = list(self._counters.values())
            gauges = list(self._gauges.values())
            histograms = list(self._histograms.values())
        for collector in collectors:
            try:
                collector()
            except Exception:
                pass
        lines: list[str] = []
        version = os.environ.get("APP_VERSION", "").strip() or "dev"
        labels = _with_service({"version": version}, service)
        lines += [
            "# HELP coverletter_build_info Build information for the running service.",
            "# TYPE coverletter_build_info gauge",
            f"coverletter_build_info{_format_labels(labels)} 1",
            "# HELP coverletter_start_time_seconds Unix timestamp when the process started.",
            "# TYPE coverletter_start_time_seconds gauge",
            f"coverletter_start_time_seconds{_format_labels(_with_service(None, service))} {_format_value(_START_TIME)}",
            "# HELP coverletter_heartbeat_timestamp_seconds Unix timestamp of the last process heartbeat.",
            "# TYPE coverletter_heartbeat_timestamp_seconds gauge",
            f"coverletter_heartbeat_timestamp_seconds{_format_labels(_with_service(None, service))} {_format_value(_HEARTBEAT)}",
            "# HELP coverletter_ready Whether the service reports ready.",
            "# TYPE coverletter_ready gauge",
            f"coverletter_ready{_format_labels(_with_service(None, service))} {1 if _READY else 0}",
            "# HELP coverletter_process_resident_memory_bytes Resident memory size in bytes.",
            "# TYPE coverletter_process_resident_memory_bytes gauge",
            f"coverletter_process_resident_memory_bytes{_format_labels(_with_service(None, service))} {_process_rss_bytes()}",
            "# HELP coverletter_process_cpu_seconds_total Total user and system CPU time spent in seconds.",
            "# TYPE coverletter_process_cpu_seconds_total counter",
            f"coverletter_process_cpu_seconds_total{_format_labels(_with_service(None, service))} {_format_value(_process_cpu_seconds())}",
            "# HELP coverletter_process_threads Current number of OS threads.",
            "# TYPE coverletter_process_threads gauge",
            f"coverletter_process_threads{_format_labels(_with_service(None, service))} {threading.active_count()}",
        ]
        for metric in sorted(counters, key=lambda m: m.name):
            lines.extend(metric.render(service))
        for metric in sorted(gauges, key=lambda m: m.name):
            lines.extend(metric.render(service))
        for metric in sorted(histograms, key=lambda m: m.name):
            lines.extend(metric.render(service))
        return "\n".join(lines) + "\n"


def _process_rss_bytes() -> int:
    try:
        with open("/proc/self/status", "r", encoding="utf-8") as handle:
            for line in handle:
                if line.startswith("VmRSS:"):
                    return int(line.split()[1]) * 1024
    except Exception:
        pass
    try:
        return int(resource.getrusage(resource.RUSAGE_SELF).ru_maxrss) * 1024
    except Exception:
        return 0


def _process_cpu_seconds() -> float:
    try:
        usage = resource.getrusage(resource.RUSAGE_SELF)
        return float(usage.ru_utime + usage.ru_stime)
    except Exception:
        return 0.0


REGISTRY = Registry()


def counter(name: str, help_text: str) -> Counter:
    return REGISTRY.counter(name, help_text)


def gauge(name: str, help_text: str) -> Gauge:
    return REGISTRY.gauge(name, help_text)


def histogram(name: str, help_text: str, buckets: Iterable[float] = DEFAULT_BUCKETS) -> Histogram:
    return REGISTRY.histogram(name, help_text, buckets)


def _record_readiness(readiness: Callable[[], dict[str, bool]] | None) -> dict[str, bool]:
    global _READY
    if readiness is None:
        _READY = True
        return {}
    deps = readiness() or {}
    dep_gauge = gauge(
        "coverletter_dependency_up", "Whether a service dependency is reachable."
    )
    ready = True
    for name, ok in deps.items():
        dep_gauge.set({"dependency": name}, 1 if ok else 0)
        if not ok:
            ready = False
    _READY = ready
    return deps


def start_metrics_server(
    service: str | None = None,
    *,
    readiness: Callable[[], dict[str, bool]] | None = None,
    collectors: Iterable[Callable[[], None]] = (),
    addr: str | None = None,
    logger=None,
) -> bool:
    """Start the internal metrics/health HTTP server. Best-effort, idempotent."""
    global _SERVER_STARTED
    global _READY
    init(service)
    for collector in collectors:
        if collector is not None:
            REGISTRY.add_collector(collector)
    if readiness is not None:
        REGISTRY.add_collector(lambda: _record_readiness(readiness))
    with _LOCK:
        if _SERVER_STARTED:
            return True
        _SERVER_STARTED = True

    def heartbeat_loop():
        while True:
            time.sleep(10)
            touch_heartbeat()

    threading.Thread(target=heartbeat_loop, name="metrics-heartbeat", daemon=True).start()

    bind = (addr or os.environ.get("METRICS_ADDR", "") or "0.0.0.0:9090").strip()
    if bind.startswith(":"):
        bind = "0.0.0.0" + bind
    host, _, port_text = bind.rpartition(":")
    try:
        port = int(port_text)
    except ValueError:
        port = 9090
        host = "0.0.0.0"
    if not host:
        host = "0.0.0.0"

    class Handler(BaseHTTPRequestHandler):
        def log_message(self, format, *args):  # noqa: A003 - silence access logs
            return

        def _send(self, status: int, content_type: str, body: str) -> None:
            encoded = body.encode("utf-8")
            self.send_response(status)
            self.send_header("Content-Type", content_type)
            self.send_header("Content-Length", str(len(encoded)))
            self.end_headers()
            if self.command != "HEAD":
                self.wfile.write(encoded)

        def do_GET(self):  # noqa: N802
            if self.path == "/metrics":
                self._send(
                    200,
                    "text/plain; version=0.0.4; charset=utf-8",
                    REGISTRY.render(),
                )
                return
            if self.path == "/healthz":
                self._send(200, "text/plain; charset=utf-8", "ok\n")
                return
            if self.path == "/readyz":
                deps = _record_readiness(readiness) if readiness is not None else {}
                ready = all(deps.values()) if deps else True
                self._send(
                    200 if ready else 503,
                    "application/json",
                    json.dumps({"ready": ready, "dependencies": deps}),
                )
                return
            self._send(404, "text/plain; charset=utf-8", "not found\n")

        def do_HEAD(self):  # noqa: N802
            self.do_GET()

    class ReusableServer(ThreadingHTTPServer):
        allow_reuse_address = True
        daemon_threads = True

    try:
        server = ReusableServer((host, port), Handler)
    except OSError as exc:
        _SERVER_STARTED = False
        if logger is not None:
            logger.warning("failed to start metrics server on %s: %s", bind, exc)
        return False
    threading.Thread(
        target=server.serve_forever,
        name="metrics-server",
        daemon=True,
    ).start()
    if logger is not None:
        logger.info("metrics server listening on %s for service %s", bind, service or _service_name())
    return True


def make_redis_queue_collector(
    client_factory: Callable[[], object],
    queues: Iterable[str],
    *,
    zset_queues: Iterable[str] = (),
    extra_collector: Callable[[object], None] | None = None,
) -> Callable[[], None]:
    """Build a scrape-time collector that publishes queue depth and age gauges.

    Depth reads are cheap Redis commands (LLEN/ZCARD). The client is created
    lazily and recreated after an error so a scrape never blocks the app and
    recovery is automatic.
    """
    queue_names = [q for q in queues if q]
    zset_names = set(zset_queues)
    state: dict[str, object] = {"client": None, "lock": threading.Lock()}
    depth_gauge = gauge("coverletter_queue_depth", "Number of pending messages in a Redis queue.")
    oldest_gauge = gauge(
        "coverletter_queue_oldest_age_seconds",
        "Age in seconds of the oldest pending message in a sorted-set queue.",
    )
    dep_gauge = gauge("coverletter_dependency_up", "Whether a service dependency is reachable.")

    def collect() -> None:
        with state["lock"]:
            client = state["client"]
            if client is None:
                try:
                    client = client_factory()
                    state["client"] = client
                except Exception:
                    dep_gauge.set({"dependency": "redis"}, 0)
                    return
            try:
                for queue_name in queue_names:
                    if queue_name in zset_names:
                        depth = int(client.zcard(queue_name) or 0)
                        depth_gauge.set({"queue": queue_name}, depth)
                        oldest = client.zrange(queue_name, 0, 0, withscores=True) or []
                        if oldest:
                            score = float(oldest[0][1])
                            age = max(0.0, time.time() - score / 1000.0)
                            oldest_gauge.set({"queue": queue_name}, age)
                        else:
                            oldest_gauge.set({"queue": queue_name}, 0)
                    else:
                        depth = int(client.llen(queue_name) or 0)
                        depth_gauge.set({"queue": queue_name}, depth)
                if extra_collector is not None:
                    extra_collector(client)
                dep_gauge.set({"dependency": "redis"}, 1)
            except Exception:
                dep_gauge.set({"dependency": "redis"}, 0)
                state["client"] = None

    return collect
