#!/usr/bin/env python3
"""Scrape internal Cover Letter Prometheus endpoints for Zabbix active checks.

The Zabbix agent runs inside the Swarm overlay network and receives a service
name from its UserParameter. It resolves all Swarm tasks for that service and
merges their Prometheus exposition so scaled workers are represented correctly.
If a target is unreachable the script still emits a valid exposition with
coverletter_target_up=0 so the Zabbix master item stays supported.
"""
from __future__ import annotations

import math
import os
import re
import socket
import sys
import time
import urllib.request
from typing import Dict, List, Tuple

# service key -> (docker service DNS prefix, port, metrics path)
SERVICE_TARGETS = {
    "api": ("coverletter-api", 9090, "/metrics"),
    "emailer": ("coverletter-emailer", 9090, "/metrics"),
    "alerter": ("coverletter-alerter", 9090, "/metrics"),
    "ai-scorer": ("ai-scorer", 9090, "/metrics"),
    "web-crawler": ("web-crawler", 9090, "/metrics"),
    "crawler-scheduler": ("crawler-scheduler", 9090, "/metrics"),
    "crawler-ycombinator": ("crawler-ycombinator", 9090, "/metrics"),
    "crawler-hackernews": ("crawler-hackernews", 9090, "/metrics"),
    "crawler-ats-job-extraction": ("crawler-ats-job-extraction", 9090, "/metrics"),
    "crawler-levelsfyi": ("crawler-levelsfyi", 9090, "/metrics"),
    "crawler-4dayweek": ("crawler-4dayweek", 9090, "/metrics"),
    "enrichment-ats-enrichment": ("enrichment-ats-enrichment", 9090, "/metrics"),
    "enrichment-heuristic-careers": ("enrichment-heuristic-careers", 9090, "/metrics"),
    "enrichment-retiring-jobs": ("enrichment-retiring-jobs", 9090, "/metrics"),
    "frontend": ("coverletter-frontend", 9090, "/metrics"),
}

SAMPLE_RE = re.compile(r"^([a-zA-Z_:][a-zA-Z0-9_:]*)(?:\{(.*)\})?\s+(\S+)(?:\s+\S+)?$")
SUM_GAUGES = {
    "coverletter_scorer_active_jobs",
    "coverletter_http_requests_in_flight",
    "coverletter_process_resident_memory_bytes",
    "coverletter_process_cpu_seconds_total",
    "coverletter_process_threads",
    "coverletter_process_goroutines",
    "coverletter_process_heap_alloc_bytes",
    "coverletter_process_memory_sys_bytes",
}


def resolve_tasks(service_name: str, port: int) -> List[str]:
    ips: List[str] = []
    for host in (f"tasks.{service_name}", f"tasks.coverletter_{service_name}", service_name):
        try:
            infos = socket.getaddrinfo(host, port, socket.AF_INET, socket.SOCK_STREAM)
        except OSError:
            continue
        seen = set()
        for info in infos:
            ip = info[4][0]
            if ip not in seen:
                seen.add(ip)
                ips.append(ip)
        if ips:
            break
    return ips


def fetch(url: str, timeout: float) -> str:
    request = urllib.request.Request(url, headers={"Accept": "text/plain"})
    with urllib.request.urlopen(request, timeout=timeout) as response:
        return response.read().decode("utf-8", errors="replace")


def should_sum(name: str) -> bool:
    if name in SUM_GAUGES:
        return True
    return (
        name.endswith("_total")
        or name.endswith("_bucket")
        or name.endswith("_sum")
        or name.endswith("_count")
    )


def parse_samples(text: str) -> List[Tuple[str, str, str]]:
    samples: List[Tuple[str, str, str]] = []
    for raw_line in text.splitlines():
        line = raw_line.strip()
        if not line or line.startswith("#"):
            continue
        match = SAMPLE_RE.match(line)
        if not match:
            continue
        name, labels, value = match.groups()
        labels = (labels or "").replace(" ", "")
        samples.append((name, labels, value))
    return samples


def parse_value(value: str) -> float:
    try:
        parsed = float(value)
    except ValueError:
        return math.nan
    return parsed


def format_value(value: float) -> str:
    if math.isnan(value):
        return "NaN"
    if value == int(value):
        return str(int(value))
    return repr(value)


def merge_targets(service: str, targets: List[str], port: int, path: str, timeout: float):
    merged: Dict[Tuple[str, str], float] = {}
    successful = 0
    for target in targets:
        url = f"http://{target}:{port}{path}"
        try:
            text = fetch(url, timeout)
        except Exception:
            continue
        samples = parse_samples(text)
        successful += 1
        for name, labels, raw_value in samples:
            value = parse_value(raw_value)
            key = (name, labels)
            if key not in merged:
                merged[key] = value
                continue
            current = merged[key]
            if should_sum(name):
                merged[key] = current + value
            elif math.isnan(current) or value > current:
                merged[key] = value
    return merged, successful


def render(service: str, merged: Dict[Tuple[str, str], float], successful: int) -> str:
    lines: List[str] = []
    for (name, labels), value in sorted(merged.items()):
        lines.append(f"{name}{{{labels}}} {format_value(value)}" if labels else f"{name} {format_value(value)}")
    state = 1 if successful > 0 else 0
    lines.append(f'coverletter_target_up{{service="{service}"}} {state}')
    lines.append(
        f'# HELP coverletter_target_up Whether the observability scrape target for a service is reachable.'
    )
    lines.append(
        f'# TYPE coverletter_target_up gauge'
    )
    # Reorder comments before samples for valid exposition ordering.
    body = [line for line in lines if not line.startswith("#")]
    comments = [line for line in lines if line.startswith("#")]
    return "\n".join(comments + body) + "\n"


def main() -> int:
    if len(sys.argv) != 2:
        sys.stderr.write("usage: curator-metrics.py <service>\n")
        return 2
    service = sys.argv[1].strip()
    if service not in SERVICE_TARGETS:
        sys.stdout.write(
            f'# HELP coverletter_target_up Whether the observability scrape target for a service is reachable.\n'
            f'# TYPE coverletter_target_up gauge\n'
            f'coverletter_target_up{{service="{service}"}} 0\n'
        )
        return 0
    service_name, port, path = SERVICE_TARGETS[service]
    timeout = float(os.environ.get("CURATOR_SCRAPE_TIMEOUT_SECONDS", "3"))
    targets = resolve_tasks(service_name, port)
    if not targets:
        # Try the VIP name directly as a fallback.
        targets = [service_name]
    merged, successful = merge_targets(service, targets, port, path, timeout)
    sys.stdout.write(render(service, merged, successful))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
