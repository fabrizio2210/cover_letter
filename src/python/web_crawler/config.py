from __future__ import annotations

import os
from dataclasses import dataclass


JOB_SCORING_QUEUE = "job_scoring_queue"
CRAWLER_TRIGGER_QUEUE = "crawler_trigger_queue"
CRAWLER_PROGRESS_CHANNEL = "crawler_progress_channel"
CRAWLER_ATS_JOB_EXTRACTION_QUEUE = "crawler_ats_job_extraction_queue"
CRAWLER_ENRICHMENT_ATS_ENRICHMENT_QUEUE = "enrichment_ats_enrichment_queue"
CRAWLER_ENRICHMENT_HEURISTIC_CAREERS_QUEUE = "enrichment_heuristic_careers_queue"
CRAWLER_LEVELSFYI_QUEUE = "crawler_levelsfyi_queue"
CRAWLER_YCOMBINATOR_QUEUE = "crawler_ycombinator_queue"
CRAWLER_HACKERNEWS_QUEUE = "crawler_hackernews_queue"
CRAWLER_4DAYWEEK_QUEUE = "crawler_4dayweek_queue"
CRAWLER_ENRICHMENT_RETIRING_JOBS_QUEUE = "enrichment_retiring_jobs_queue"
JOB_UPDATE_CHANNEL = "job_update_channel"

DEFAULT_USER_AGENT = (
    "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 "
    "(KHTML, like Gecko) Chrome/123.0.0.0 Safari/537.36"
)


def _parse_csv(value: str) -> list[str]:
    return [item.strip() for item in value.split(",") if item.strip()]


def _parse_bool(value: str | None, default: bool = False) -> bool:
    if value is None:
        return default
    normalized = value.strip().casefold()
    if normalized in {"1", "true", "yes", "on"}:
        return True
    if normalized in {"0", "false", "no", "off"}:
        return False
    return default


@dataclass(slots=True)
class CrawlerConfig:
    mongo_host: str
    db_name: str
    http_timeout_seconds: int = 20
    http_connect_timeout_seconds: int = 5
    http_max_redirects: int = 5
    http_max_response_bytes: int = 5 * 1024 * 1024
    max_retries: int = 3
    base_delay_ms: int = 1500
    max_delay_ms: int = 15000
    user_agent: str = DEFAULT_USER_AGENT
    enabled_sources: list[str] | None = None
    yc_hits_per_page: int = 100
    yc_max_companies: int = 500
    yc_max_companies_per_role: int | None = None
    hn_max_threads: int = 3
    hn_comments_hits_per_page: int = 500
    hn_max_comments_per_thread: int = 1000
    hn_max_companies_per_role: int = 50
    levelsfyi_max_companies_per_role: int = 50
    serper_api_key: str | None = None
    serper_search_url: str = "https://google.serper.dev/search"
    serper_daily_call_budget: int = 250
    serper_circuit_breaker_failure_threshold: int = 5
    serper_circuit_breaker_cooldown_seconds: int = 900
    force_serp_retry_on_prior_attempt: bool = False
    redis_host: str = "localhost"
    redis_port: int = 6379
    redis_sentinels: str | None = None
    redis_master_name: str | None = None
    enable_scoring_enqueue: bool = False
    referer: str = "https://4dayweek.io/jobs"
    crawler_trigger_queue_name: str = CRAWLER_TRIGGER_QUEUE
    crawler_max_concurrent_runs: int = 1
    crawler_active_run_ttl_seconds: int = 7200
    crawler_completion_cooldown_seconds: int = 1800
    crawler_trigger_queue_max_depth: int = 500
    crawler_enrichment_fanout_cooldown_seconds: int = 86400
    crawler_enrichment_fanout_max_per_trigger: int = 100
    crawler_scheduler_enabled: bool = False
    crawler_scheduler_cron: str = "0 */6 * * *"
    crawler_scheduler_scan_batch_size: int = 200
    crawler_scheduler_db_timeout_seconds: int = 30
    crawler_scheduler_heartbeat_interval_seconds: int = 30
    crawler_scheduler_status_key: str = "coverletter:crawler:scheduler:status"
    crawler_ats_job_extraction_queue_name: str = CRAWLER_ATS_JOB_EXTRACTION_QUEUE
    crawler_enrichment_ats_enrichment_queue_name: str = CRAWLER_ENRICHMENT_ATS_ENRICHMENT_QUEUE
    crawler_enrichment_heuristic_careers_queue_name: str = CRAWLER_ENRICHMENT_HEURISTIC_CAREERS_QUEUE
    crawler_enable_heuristic_careers_fallback: bool = False
    crawler_heuristic_careers_queue_max_depth: int = 1000
    heuristic_model_dir: str = "/app/models/heuristic_cross_encoder"
    heuristic_model_name: str = "cross-encoder/ms-marco-MiniLM-L-6-v2"
    heuristic_max_depth: int = 2
    heuristic_max_pages_per_company: int = 6
    heuristic_max_candidates_per_page: int = 50
    heuristic_score_threshold: float = 0.0
    heuristic_per_company_timeout_seconds: int = 25
    heuristic_retry_cooldown_days: int = 30
    heuristic_test_mode: bool = False
    crawler_levelsfyi_queue_name: str = CRAWLER_LEVELSFYI_QUEUE
    crawler_ycombinator_queue_name: str = CRAWLER_YCOMBINATOR_QUEUE
    crawler_hackernews_queue_name: str = CRAWLER_HACKERNEWS_QUEUE
    crawler_4dayweek_queue_name: str = CRAWLER_4DAYWEEK_QUEUE
    crawler_progress_channel_name: str = CRAWLER_PROGRESS_CHANNEL
    job_scoring_queue_name: str = JOB_SCORING_QUEUE
    enable_workflow_dispatch_mode: bool = False
    crawler_enrichment_retiring_jobs_queue_name: str = CRAWLER_ENRICHMENT_RETIRING_JOBS_QUEUE
    job_update_channel_name: str = JOB_UPDATE_CHANNEL

    @classmethod
    def from_env(cls) -> "CrawlerConfig":
        enabled_sources = _parse_csv(os.getenv("CRAWLER_ENABLED_SOURCES", "ycombinator,hackernews"))
        yc_max_companies_per_role = os.getenv("CRAWLER_YC_MAX_COMPANIES_PER_ROLE")
        return cls(
            mongo_host=os.getenv("MONGO_HOST", "mongodb://localhost:27017/"),
            db_name=os.getenv("DB_NAME", "cover_letter_global"),
            http_timeout_seconds=int(os.getenv("CRAWLER_HTTP_TIMEOUT_SECONDS", "20")),
            http_connect_timeout_seconds=int(os.getenv("CRAWLER_HTTP_CONNECT_TIMEOUT_SECONDS", "5")),
            http_max_redirects=int(os.getenv("CRAWLER_HTTP_MAX_REDIRECTS", "5")),
            http_max_response_bytes=int(os.getenv("CRAWLER_HTTP_MAX_RESPONSE_BYTES", str(5 * 1024 * 1024))),
            max_retries=int(os.getenv("CRAWLER_MAX_RETRIES", "3")),
            base_delay_ms=int(os.getenv("CRAWLER_BASE_DELAY_MS", "1500")),
            max_delay_ms=int(os.getenv("CRAWLER_MAX_DELAY_MS", "15000")),
            user_agent=os.getenv("CRAWLER_USER_AGENT", DEFAULT_USER_AGENT),
            enabled_sources=enabled_sources,
            yc_hits_per_page=max(1, min(int(os.getenv("CRAWLER_YC_HITS_PER_PAGE", "100")), 1000)),
            yc_max_companies=max(1, int(os.getenv("CRAWLER_YC_MAX_COMPANIES", "500"))),
            yc_max_companies_per_role=max(1, int(yc_max_companies_per_role)) if yc_max_companies_per_role else None,
            hn_max_threads=max(1, int(os.getenv("CRAWLER_HN_MAX_THREADS", "5"))),
            hn_comments_hits_per_page=max(1, min(int(os.getenv("CRAWLER_HN_COMMENTS_HITS_PER_PAGE", "500")), 1000)),
            hn_max_comments_per_thread=max(1, int(os.getenv("CRAWLER_HN_MAX_COMMENTS_PER_THREAD", "1000"))),
            hn_max_companies_per_role=max(1, int(os.getenv("CRAWLER_HN_MAX_COMPANIES_PER_ROLE", "50"))),
            levelsfyi_max_companies_per_role=max(1, int(os.getenv("CRAWLER_LEVELSFYI_MAX_COMPANIES_PER_ROLE", "50"))),
            serper_api_key=os.getenv("SERPER_API_KEY") or None,
            serper_search_url=os.getenv("SERPER_SEARCH_URL", "https://google.serper.dev/search"),
            serper_daily_call_budget=max(1, int(os.getenv("SERPER_DAILY_CALL_BUDGET", "250"))),
            serper_circuit_breaker_failure_threshold=max(1, int(os.getenv("SERPER_CIRCUIT_BREAKER_FAILURE_THRESHOLD", "5"))),
            serper_circuit_breaker_cooldown_seconds=max(1, int(os.getenv("SERPER_CIRCUIT_BREAKER_COOLDOWN_SECONDS", "900"))),
            force_serp_retry_on_prior_attempt=_parse_bool(os.getenv("CRAWLER_FORCE_SERP_RETRY_ON_PRIOR_ATTEMPT"), default=False),
            redis_host=os.getenv("REDIS_HOST", "localhost"),
            redis_port=int(os.getenv("REDIS_PORT", "6379")),
            redis_sentinels=os.getenv("REDIS_SENTINELS") or None,
            redis_master_name=os.getenv("REDIS_MASTER_NAME") or None,
            enable_scoring_enqueue=_parse_bool(os.getenv("CRAWLER_ENABLE_SCORING_ENQUEUE"), default=False),
            referer=os.getenv("CRAWLER_REFERER", "https://4dayweek.io/jobs"),
            crawler_trigger_queue_name=os.getenv("CRAWLER_TRIGGER_QUEUE_NAME", CRAWLER_TRIGGER_QUEUE),
            crawler_max_concurrent_runs=int(os.getenv("CRAWLER_MAX_CONCURRENT_RUNS", "1")),
            crawler_active_run_ttl_seconds=int(os.getenv("CRAWLER_ACTIVE_RUN_TTL_SECONDS", "7200")),
            crawler_completion_cooldown_seconds=max(1, int(os.getenv("CRAWLER_COMPLETION_COOLDOWN_SECONDS", "1800"))),
            crawler_trigger_queue_max_depth=max(1, int(os.getenv("CRAWLER_TRIGGER_QUEUE_MAX_DEPTH", "500"))),
            crawler_enrichment_fanout_cooldown_seconds=max(1, int(os.getenv("CRAWLER_ENRICHMENT_FANOUT_COOLDOWN_SECONDS", "86400"))),
            crawler_enrichment_fanout_max_per_trigger=max(1, int(os.getenv("CRAWLER_ENRICHMENT_FANOUT_MAX_PER_TRIGGER", "100"))),
            crawler_scheduler_enabled=_parse_bool(os.getenv("CRAWLER_SCHEDULER_ENABLED"), default=False),
            crawler_scheduler_cron=os.getenv("CRAWLER_SCHEDULER_CRON", "0 */6 * * *"),
            crawler_scheduler_scan_batch_size=int(os.getenv("CRAWLER_SCHEDULER_SCAN_BATCH_SIZE", "200")),
            crawler_scheduler_db_timeout_seconds=int(os.getenv("CRAWLER_SCHEDULER_DB_TIMEOUT_SECONDS", "30")),
            crawler_scheduler_heartbeat_interval_seconds=int(os.getenv("CRAWLER_SCHEDULER_HEARTBEAT_INTERVAL_SECONDS", "30")),
            crawler_scheduler_status_key=os.getenv("CRAWLER_SCHEDULER_STATUS_KEY", "coverletter:crawler:scheduler:status"),
            crawler_ats_job_extraction_queue_name=os.getenv("CRAWLER_ATS_JOB_EXTRACTION_QUEUE_NAME", CRAWLER_ATS_JOB_EXTRACTION_QUEUE),
            crawler_enrichment_ats_enrichment_queue_name=os.getenv("CRAWLER_ENRICHMENT_ATS_ENRICHMENT_QUEUE_NAME", CRAWLER_ENRICHMENT_ATS_ENRICHMENT_QUEUE),
            crawler_enrichment_heuristic_careers_queue_name=os.getenv("CRAWLER_ENRICHMENT_HEURISTIC_CAREERS_QUEUE_NAME", CRAWLER_ENRICHMENT_HEURISTIC_CAREERS_QUEUE),
            crawler_enable_heuristic_careers_fallback=_parse_bool(os.getenv("CRAWLER_ENABLE_HEURISTIC_CAREERS_FALLBACK"), default=False),
            crawler_heuristic_careers_queue_max_depth=max(1, int(os.getenv("CRAWLER_HEURISTIC_CAREERS_QUEUE_MAX_DEPTH", "1000"))),
            heuristic_model_dir=os.getenv("HEURISTIC_MODEL_DIR", "/app/models/heuristic_cross_encoder"),
            heuristic_model_name=os.getenv("HEURISTIC_MODEL_NAME", "cross-encoder/ms-marco-MiniLM-L-6-v2"),
            heuristic_max_depth=max(0, int(os.getenv("HEURISTIC_MAX_DEPTH", "2"))),
            heuristic_max_pages_per_company=max(1, int(os.getenv("HEURISTIC_MAX_PAGES_PER_COMPANY", "6"))),
            heuristic_max_candidates_per_page=max(1, int(os.getenv("HEURISTIC_MAX_CANDIDATES_PER_PAGE", "50"))),
            heuristic_score_threshold=float(os.getenv("HEURISTIC_SCORE_THRESHOLD", "0.0")),
            heuristic_per_company_timeout_seconds=max(1, int(os.getenv("HEURISTIC_PER_COMPANY_TIMEOUT_SECONDS", "25"))),
            heuristic_retry_cooldown_days=max(1, int(os.getenv("HEURISTIC_RETRY_COOLDOWN_DAYS", "30"))),
            heuristic_test_mode=_parse_bool(os.getenv("HEURISTIC_TEST_MODE"), default=False),
            crawler_levelsfyi_queue_name=os.getenv("CRAWLER_LEVELSFYI_QUEUE_NAME", CRAWLER_LEVELSFYI_QUEUE),
            crawler_ycombinator_queue_name=os.getenv("CRAWLER_YCOMBINATOR_QUEUE_NAME", CRAWLER_YCOMBINATOR_QUEUE),
            crawler_hackernews_queue_name=os.getenv("CRAWLER_HACKERNEWS_QUEUE_NAME", CRAWLER_HACKERNEWS_QUEUE),
            crawler_4dayweek_queue_name=os.getenv("CRAWLER_4DAYWEEK_QUEUE_NAME", CRAWLER_4DAYWEEK_QUEUE),
            crawler_progress_channel_name=os.getenv("CRAWLER_PROGRESS_CHANNEL_NAME", CRAWLER_PROGRESS_CHANNEL),
            job_scoring_queue_name=os.getenv("JOB_SCORING_QUEUE_NAME", JOB_SCORING_QUEUE),
            enable_workflow_dispatch_mode=_parse_bool(os.getenv("CRAWLER_ENABLE_WORKFLOW_DISPATCH_MODE"), default=False),
            crawler_enrichment_retiring_jobs_queue_name=os.getenv("CRAWLER_ENRICHMENT_RETIRING_JOBS_QUEUE_NAME", CRAWLER_ENRICHMENT_RETIRING_JOBS_QUEUE),
            job_update_channel_name=os.getenv("JOB_UPDATE_CHANNEL_NAME", JOB_UPDATE_CHANNEL),
        )
