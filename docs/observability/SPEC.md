# Observability Specification

This document is the canonical contract for application-level observability of
The Curator services. Zabbix is the monitoring and alerting system; the app
exposes machine-readable telemetry and a Swarm-side Zabbix Agent 2 scrapes it
using active checks.

## Goals and constraints

- No service publishes a metrics or health port outside the `coverletter_backend` overlay network.
- Telemetry must be cheap enough for Raspberry Pi nodes: metrics are in-process counters/gauges and cheap Redis reads, never full MongoDB scans per scrape.
- Metric labels are low-cardinality. Never use `user_id`, `identity_id`, `job_id`, `email`, `run_id`, or free-form text as label values.
- Logs must never contain emails, tokens, passwords, OTPs, or job descriptions.
- Metrics are scraped by the `zabbix-agent` Swarm service; no inbound connection from the Zabbix server is required.

## Standard endpoints

Every long-running service exposes an internal HTTP server on `METRICS_ADDR`
(default `:9090`):

| Path | Purpose |
|---|---|
| `GET /metrics` | Prometheus text exposition (`text/plain; version=0.0.4`) |
| `GET /healthz` | Process liveness, HTTP 200 |
| `GET /readyz` | Dependency readiness, HTTP 200 or 503 JSON `{ready, dependencies}` |

The frontend nginx container serves `GET /healthz` and a minimal `/metrics`
document on internal port `9090`; port `80` remains the public Traefik-served
application only. The metrics endpoints are not routed through Traefik and
are excluded from auth, rate limiting, and access-log noise.

Services set `SERVICE_NAME` (or pass it to the metrics server) and optionally
`APP_VERSION` for `coverletter_build_info`.

### Shared metrics

All services export:

- `coverletter_build_info{service,version}`
- `coverletter_start_time_seconds{service}`
- `coverletter_heartbeat_timestamp_seconds{service}`
- `coverletter_ready{service}`
- `coverletter_dependency_up{service,dependency}` for readiness checks or Redis-backed collectors
- process metrics (`coverletter_process_*`)

### API metrics (`service="api"`)

- `coverletter_http_requests_total{service,route,method,status_class}`
- `coverletter_http_request_duration_seconds` histogram by `route` and `method`
- SSE stream routes (`/api/job-descriptions/stream`, `/api/crawls/stream`, `/api/scoring/stream`) are counted in request totals and in-flight gauges but excluded from request duration metrics and the rolling 5xx/latency window
- `coverletter_http_requests_in_flight`
- `coverletter_http_5xx_ratio_5m`
- `coverletter_http_request_duration_seconds_avg_5m`
- `coverletter_auth_failures_total{kind}`
- `coverletter_queue_depth{queue}` and `coverletter_queue_oldest_age_seconds{queue}`
- `coverletter_active_crawls`
- `coverletter_scheduler_online`, `coverletter_scheduler_heartbeat_age_seconds`, `coverletter_scheduler_running`, `coverletter_scheduler_effective_enabled`, `coverletter_scheduler_last_tick_enqueued`, `coverletter_scheduler_last_tick_errors`

`X-Request-ID` is accepted from callers only when it is `1..64` safe ASCII characters `[A-Za-z0-9._:-]`; invalid or oversized values are replaced with a generated safe ID before being echoed or recorded.

### Worker and workflow metrics

- `coverletter_workflow_runs_total{workflow,outcome}` where outcome is `completed`, `failed`, or `rejected`
- `coverletter_workflow_duration_seconds{workflow}` histogram
- `coverletter_workflow_last_success_timestamp_seconds{workflow}`
- `coverletter_workflow_last_failure_timestamp_seconds{workflow}`
- `coverletter_workflow_completed_items_total{workflow}`
- `coverletter_queue_depth{queue}`, `coverletter_queue_oldest_age_seconds{queue}` for sorted-set queues
- `coverletter_dispatcher_triggers_total{outcome}`, `coverletter_dispatcher_last_success_timestamp_seconds`
- `coverletter_scheduler_ticks_total{status}`, `coverletter_scheduler_triggers_enqueued_total`, `coverletter_scheduler_triggers_skipped_total{reason}`, `coverletter_scheduler_tick_errors_total`, `coverletter_scheduler_heartbeat_timestamp_seconds`, `coverletter_scheduler_last_tick_timestamp_seconds`, `coverletter_scheduler_last_tick_enqueued`, `coverletter_scheduler_last_tick_errors`
- `coverletter_scorer_jobs_total{outcome}`, `coverletter_scorer_job_duration_seconds{outcome}`, `coverletter_scorer_last_success_timestamp_seconds`, `coverletter_scorer_last_failure_timestamp_seconds`, `coverletter_scorer_active_jobs`, `coverletter_scorer_invalid_messages_total{reason}`
- `coverletter_gemini_requests_total{outcome}`, `coverletter_gemini_request_duration_seconds{outcome}`, `coverletter_gemini_tokens_total{kind}`
- `coverletter_emails_sent_total{type}`, `coverletter_emails_failed_total{type}`, `coverletter_emails_rejected_total{reason}`, `coverletter_emails_retry_total{type}`, `coverletter_email_delivery_duration_seconds{type}`, `coverletter_emailer_last_success_timestamp_seconds`
- `coverletter_alerter_ticks_total{outcome}`, `coverletter_alerter_tick_duration_seconds`, `coverletter_alerter_alerts_evaluated_total`, `coverletter_alerter_digests_enqueued_total`, `coverletter_alerter_retirement_checks_enqueued_total`, `coverletter_alerter_last_success_timestamp_seconds`

## Zabbix Agent 2 integration

A single-replica `zabbix-agent` service runs in the production stack on
`coverletter_backend`. It uses **active checks only** and connects outbound to
the Zabbix server; no ports are published and no Traefik route is added.

### Secrets and configuration

- `COVERLETTER_ZBX_SERVER_ACTIVE` is a required external Swarm secret mounted only into the agent service. It contains the Zabbix server/proxy `ServerActive` endpoint. It is never committed or logged.
- `ZBX_HOSTNAME` is plain stack configuration (default `coverletter-app`) because it is an internal name. It must match the active-agent host name in Zabbix.
- Optional TLS PSK material, if introduced later, must also be supplied as Swarm secrets and never committed.
- The container entrypoint generates the agent config in a private runtime file from the secret and starts `zabbix_agent2 -f`.

### UserParameter contract

The agent exposes:

```text
UserParameter=curator.metrics[*],/usr/local/bin/curator-metrics.py "$1"
```

The Zabbix host uses active-agent master items `curator.metrics[<service>]` with
30–60s update intervals; the returned Prometheus text is parsed on the Zabbix
server (Prometheus pattern / Prometheus to JSON preprocessing for dependent
items and LLD). Service keys are:

`api`, `emailer`, `alerter`, `ai-scorer`, `web-crawler`, `crawler-scheduler`,
`crawler-ycombinator`, `crawler-hackernews`, `crawler-ats-job-extraction`,
`crawler-levelsfyi`, `crawler-4dayweek`, `enrichment-ats-enrichment`,
`enrichment-retiring-jobs`, `frontend`.

The scrape script resolves all Swarm tasks for a service, fetches `/metrics`
with a short timeout, merges counters/histograms by sum and gauges by max so
scaled workers are represented coherently, and always returns valid exposition
including `coverletter_target_up{service="..."} 0` when every target is
unreachable. Scrape failures never affect application availability.

Zabbix host/template/dashboard configuration is managed separately from this
repository.
