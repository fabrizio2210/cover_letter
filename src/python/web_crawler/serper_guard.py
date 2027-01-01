from __future__ import annotations

import logging
from datetime import datetime, timedelta, timezone

from src.python.web_crawler.config import CrawlerConfig

logger = logging.getLogger(__name__)

SERPER_KEY_PREFIX = "coverletter:serper:"
SERPER_DAILY_KEY_PREFIX = SERPER_KEY_PREFIX + "daily:"
SERPER_FAILURES_KEY = SERPER_KEY_PREFIX + "circuit:failures"
SERPER_OPEN_KEY = SERPER_KEY_PREFIX + "circuit:open"

_RESERVE_LUA = """
if redis.call('EXISTS', KEYS[2]) == 1 then
  local ttl = redis.call('PTTL', KEYS[2])
  if ttl <= 0 then ttl = tonumber(ARGV[2]) end
  return {0, ttl, 'circuit_open'}
end
local count = tonumber(redis.call('GET', KEYS[1]) or '0')
if count >= tonumber(ARGV[1]) then
  local ttl = redis.call('PTTL', KEYS[1])
  if ttl <= 0 then ttl = tonumber(ARGV[2]) end
  return {0, ttl, 'budget_exhausted'}
end
local new_count = redis.call('INCR', KEYS[1])
if new_count == 1 or redis.call('PTTL', KEYS[1]) <= 0 then
  redis.call('PEXPIRE', KEYS[1], ARGV[2])
end
return {1, 0, 'ok'}
"""

_FAILURE_LUA = """
local failures = redis.call('INCR', KEYS[1])
if redis.call('PTTL', KEYS[1]) <= 0 then
  redis.call('PEXPIRE', KEYS[1], ARGV[2])
end
if failures >= tonumber(ARGV[1]) then
  redis.call('SET', KEYS[2], '1', 'PX', ARGV[2])
  redis.call('DEL', KEYS[1])
end
return failures
"""


class SerperCallDenied(Exception):
    """Raised when Serper calls are paused by budget, circuit breaker, or Redis failure."""

    def __init__(self, reason: str, retry_after_seconds: int = 0):
        super().__init__(reason)
        self.reason = reason
        self.retry_after_seconds = retry_after_seconds


def serper_daily_key(now: datetime) -> str:
    utc_now = now.astimezone(timezone.utc)
    return f"{SERPER_DAILY_KEY_PREFIX}{utc_now.strftime('%Y%m%d')}"


def seconds_until_next_utc_day(now: datetime) -> int:
    utc_now = now.astimezone(timezone.utc)
    next_day = (utc_now + timedelta(days=1)).replace(
        hour=0, minute=0, second=0, microsecond=0
    )
    return max(1, int((next_day - utc_now).total_seconds()))


class SerperGuard:
    def __init__(self, redis_client, config: CrawlerConfig, *, now_fn=None):
        self.redis = redis_client
        self.config = config
        self.now_fn = now_fn or (lambda: datetime.now(timezone.utc))

    def reserve_call(self) -> None:
        now = self.now_fn()
        day_key = serper_daily_key(now)
        ttl_ms = seconds_until_next_utc_day(now) * 1000
        try:
            raw = self.redis.eval(
                _RESERVE_LUA,
                2,
                day_key,
                SERPER_OPEN_KEY,
                max(1, int(self.config.serper_daily_call_budget)),
                ttl_ms,
            )
        except Exception as exc:
            logger.warning("Serper guard unavailable; skipping paid search: %s", exc)
            raise SerperCallDenied("guard_unavailable") from exc

        values = raw or []
        allowed = int(values[0]) == 1 if len(values) > 0 else False
        retry_ms = int(values[1]) if len(values) > 1 else 0
        reason = str(values[2]) if len(values) > 2 else "denied"
        if not allowed:
            retry_seconds = max(1, (retry_ms + 999) // 1000) if retry_ms > 0 else 60
            raise SerperCallDenied(reason, retry_seconds)

    def record_success(self) -> None:
        try:
            self.redis.delete(SERPER_FAILURES_KEY)
        except Exception as exc:
            logger.warning("failed to reset Serper circuit breaker failures: %s", exc)

    def record_failure(self) -> None:
        try:
            self.redis.eval(
                _FAILURE_LUA,
                2,
                SERPER_FAILURES_KEY,
                SERPER_OPEN_KEY,
                max(1, int(self.config.serper_circuit_breaker_failure_threshold)),
                max(1, int(self.config.serper_circuit_breaker_cooldown_seconds)) * 1000,
            )
        except Exception as exc:
            logger.warning("failed to record Serper circuit breaker failure: %s", exc)
