from __future__ import annotations

import logging
from datetime import datetime, timedelta, timezone

logger = logging.getLogger(__name__)

DEFAULT_GEMINI_DAILY_REQUEST_LIMIT = 500
DEFAULT_GEMINI_DAILY_TOKEN_LIMIT = 2_000_000
GEMINI_BUDGET_KEY_PREFIX = "coverletter:ai-scorer:gemini:daily:"


class GeminiBudgetExceeded(RuntimeError):
    def __init__(self, reason: str, retry_after_seconds: int = 0):
        super().__init__(reason)
        self.reason = reason
        self.retry_after_seconds = retry_after_seconds


def resolve_positive_int(raw_value, name: str, default: int) -> int:
    raw = str(raw_value if raw_value is not None else "").strip()
    if not raw:
        return default
    try:
        value = int(raw)
    except (TypeError, ValueError) as exc:
        raise ValueError(f"{name} must be a positive integer: {raw!r}") from exc
    if value <= 0:
        raise ValueError(f"{name} must be a positive integer: {raw!r}")
    return value


def resolve_gemini_daily_request_limit(raw_value) -> int:
    return resolve_positive_int(
        raw_value,
        "AI_SCORER_GEMINI_DAILY_REQUEST_LIMIT",
        DEFAULT_GEMINI_DAILY_REQUEST_LIMIT,
    )


def resolve_gemini_daily_token_limit(raw_value) -> int:
    return resolve_positive_int(
        raw_value,
        "AI_SCORER_GEMINI_DAILY_TOKEN_LIMIT",
        DEFAULT_GEMINI_DAILY_TOKEN_LIMIT,
    )


def gemini_budget_day(now: datetime) -> str:
    return now.astimezone(timezone.utc).strftime("%Y%m%d")


def gemini_request_key(now: datetime) -> str:
    return f"{GEMINI_BUDGET_KEY_PREFIX}requests:{gemini_budget_day(now)}"


def gemini_token_key(now: datetime) -> str:
    return f"{GEMINI_BUDGET_KEY_PREFIX}tokens:{gemini_budget_day(now)}"


def seconds_until_next_utc_day(now: datetime) -> int:
    utc_now = now.astimezone(timezone.utc)
    next_day = (utc_now + timedelta(days=1)).replace(
        hour=0, minute=0, second=0, microsecond=0
    )
    return max(1, int((next_day - utc_now).total_seconds()))


_RESERVE_REQUEST_LUA = """
local requestLimit = tonumber(ARGV[1])
local tokenLimit = tonumber(ARGV[2])
local ttlMs = tonumber(ARGV[3])

local requestCount = tonumber(redis.call('GET', KEYS[1]) or '0')
if requestCount >= requestLimit then
  local ttl = redis.call('PTTL', KEYS[1])
  if ttl <= 0 then ttl = ttlMs end
  return {0, ttl, 'request_budget_exhausted'}
end

local tokenCount = tonumber(redis.call('GET', KEYS[2]) or '0')
if tokenCount >= tokenLimit then
  local ttl = redis.call('PTTL', KEYS[2])
  if ttl <= 0 then ttl = ttlMs end
  return {0, ttl, 'token_budget_exhausted'}
end

local newRequestCount = redis.call('INCR', KEYS[1])
if newRequestCount == 1 or redis.call('PTTL', KEYS[1]) <= 0 then
  redis.call('PEXPIRE', KEYS[1], ttlMs)
end
return {1, 0, 'ok'}
"""

_CHECK_BUDGET_LUA = """
local requestLimit = tonumber(ARGV[1])
local tokenLimit = tonumber(ARGV[2])
local ttlMs = tonumber(ARGV[3])

local requestCount = tonumber(redis.call('GET', KEYS[1]) or '0')
if requestCount >= requestLimit then
  local ttl = redis.call('PTTL', KEYS[1])
  if ttl <= 0 then ttl = ttlMs end
  return {0, ttl, 'request_budget_exhausted'}
end

local tokenCount = tonumber(redis.call('GET', KEYS[2]) or '0')
if tokenCount >= tokenLimit then
  local ttl = redis.call('PTTL', KEYS[2])
  if ttl <= 0 then ttl = ttlMs end
  return {0, ttl, 'token_budget_exhausted'}
end

return {1, 0, 'ok'}
"""

_RECORD_TOKENS_LUA = """
local added = tonumber(ARGV[1])
local newTotal = redis.call('INCRBY', KEYS[1], added)
if newTotal == added or redis.call('PTTL', KEYS[1]) <= 0 then
  redis.call('PEXPIRE', KEYS[1], ARGV[2])
end
return newTotal
"""


def _as_non_negative_int(value, default=0) -> int:
    try:
        return max(0, int(value))
    except (TypeError, ValueError):
        return default


class GeminiBudgetGuard:
    def __init__(
        self,
        redis_client,
        request_limit: int = DEFAULT_GEMINI_DAILY_REQUEST_LIMIT,
        token_limit: int = DEFAULT_GEMINI_DAILY_TOKEN_LIMIT,
        *,
        now_fn=None,
    ):
        self.redis = redis_client
        self.request_limit = max(1, int(request_limit))
        self.token_limit = max(1, int(token_limit))
        self.now_fn = now_fn or (lambda: datetime.now(timezone.utc))

    def _keys(self):
        now = self.now_fn()
        return now, gemini_request_key(now), gemini_token_key(now)

    def _ttl_ms(self, now: datetime) -> int:
        return seconds_until_next_utc_day(now) * 1000

    def _parse_decision(self, raw, now: datetime):
        values = raw or []
        allowed = bool(int(values[0])) if len(values) > 0 else False
        retry_ms = int(values[1]) if len(values) > 1 else 0
        reason = str(values[2]) if len(values) > 2 else "denied"
        if allowed:
            return True, 0, "ok"
        retry_seconds = max(1, (retry_ms + 999) // 1000) if retry_ms > 0 else 60
        return False, retry_seconds, reason

    def reserve_request(self) -> None:
        now, request_key, token_key = self._keys()
        ttl_ms = self._ttl_ms(now)
        try:
            raw = self.redis.eval(
                _RESERVE_REQUEST_LUA,
                2,
                request_key,
                token_key,
                self.request_limit,
                self.token_limit,
                ttl_ms,
            )
        except Exception as exc:
            logger.warning("Gemini budget guard unavailable; deferring request: %s", exc)
            raise GeminiBudgetExceeded("budget_guard_unavailable", 30) from exc
        allowed, retry_seconds, reason = self._parse_decision(raw, now)
        if not allowed:
            raise GeminiBudgetExceeded(reason, retry_seconds)

    def check_blocked(self) -> tuple[bool, int]:
        now, request_key, token_key = self._keys()
        ttl_ms = self._ttl_ms(now)
        try:
            raw = self.redis.eval(
                _CHECK_BUDGET_LUA,
                2,
                request_key,
                token_key,
                self.request_limit,
                self.token_limit,
                ttl_ms,
            )
        except Exception as exc:
            logger.warning("Gemini budget guard unavailable; pausing dequeue: %s", exc)
            return True, 30
        allowed, retry_seconds, _reason = self._parse_decision(raw, now)
        return (not allowed), retry_seconds

    def record_tokens(self, tokens) -> None:
        total = _as_non_negative_int(tokens, 0)
        if total <= 0:
            return
        now, _request_key, token_key = self._keys()
        ttl_ms = self._ttl_ms(now)
        try:
            self.redis.eval(_RECORD_TOKENS_LUA, 1, token_key, total, ttl_ms)
        except Exception as exc:
            logger.warning("Failed to record Gemini token usage: %s", exc)

    def record_usage(self, usage) -> None:
        if usage is None:
            return
        total = getattr(usage, "total_tokens", None)
        if total is None:
            input_tokens = _as_non_negative_int(getattr(usage, "input_tokens", 0), 0)
            output_tokens = _as_non_negative_int(getattr(usage, "output_tokens", 0), 0)
            total = input_tokens + output_tokens
        self.record_tokens(total)
