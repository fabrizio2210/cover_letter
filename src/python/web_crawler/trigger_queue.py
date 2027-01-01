from __future__ import annotations

import json
import time
from typing import Any

from src.python.web_crawler.workflow_messages import (
    crawl_trigger_to_json,
    parse_crawl_trigger,
)

SCHEDULED_SCORE_OFFSET_MS = 1_000_000_000_000_000
MANUAL_SOURCE = "manual"
SCHEDULED_SOURCE = "scheduled"
DEFAULT_TRIGGER_QUEUE_MAX_DEPTH = 500

_ENQUEUE_SCHEDULED_LUA = """
if redis.call('ZSCORE', KEYS[1], ARGV[1]) then
  return 0
end
if tonumber(redis.call('ZCARD', KEYS[1]) or '0') >= tonumber(ARGV[4]) then
  return -1
end
redis.call('ZADD', KEYS[1], ARGV[2], ARGV[1])
redis.call('HSET', KEYS[2], ARGV[1], ARGV[3])
return 1
"""

_ENQUEUE_OR_PROMOTE_LUA = """
local existing = redis.call('ZSCORE', KEYS[1], ARGV[1])
if not existing then
  redis.call('ZADD', KEYS[1], ARGV[2], ARGV[1])
  redis.call('HSET', KEYS[2], ARGV[1], ARGV[3])
  return {'added', ''}
end
if tonumber(existing) < tonumber(ARGV[4]) then
  local payload = redis.call('HGET', KEYS[2], ARGV[1])
  local run_id = ''
  if payload then
    local ok, decoded = pcall(cjson.decode, payload)
    if ok and decoded then run_id = tostring(decoded.run_id or '') end
  end
  return {'manual_duplicate', run_id}
end
redis.call('ZADD', KEYS[1], 'XX', ARGV[2], ARGV[1])
local payload = redis.call('HGET', KEYS[2], ARGV[1])
local run_id = ''
if payload then
  local ok, decoded = pcall(cjson.decode, payload)
  if ok and decoded then
    run_id = tostring(decoded.run_id or '')
    decoded.trigger_source = ARGV[5]
    redis.call('HSET', KEYS[2], ARGV[1], cjson.encode(decoded))
  end
else
  redis.call('HSET', KEYS[2], ARGV[1], ARGV[3])
end
return {'promoted', run_id}
"""

_POP_LUA = """
local popped = redis.call('ZPOPMIN', KEYS[1], 1)
if #popped == 0 then return nil end
local member = popped[1]
local payload = redis.call('HGET', KEYS[2], member)
redis.call('HDEL', KEYS[2], member)
return {member, payload or ''}
"""


def queue_meta_key(queue_name: str) -> str:
    return f"{queue_name}:meta"


def canonical_queue_member(identity_id: str, user_id: str) -> str:
    return json.dumps(
        {"identity_id": identity_id, "user_id": user_id},
        sort_keys=True,
        separators=(",", ":"),
    )


def now_ms() -> int:
    return int(time.time() * 1000)


def manual_score(timestamp_ms: int | None = None) -> int:
    return now_ms() if timestamp_ms is None else timestamp_ms


def scheduled_score(timestamp_ms: int | None = None) -> int:
    return SCHEDULED_SCORE_OFFSET_MS + (now_ms() if timestamp_ms is None else timestamp_ms)


def _eval(redis_client, script: str, keys: list[str], args: list[Any]) -> Any:
    return redis_client.eval(script, len(keys), *keys, *args)


def enqueue_scheduled_trigger(
    redis_client,
    queue_name: str,
    payload,
    max_depth: int = DEFAULT_TRIGGER_QUEUE_MAX_DEPTH,
) -> str:
    """Insert a scheduled trigger, returning enqueued, duplicate, or queue_full."""
    if not payload.user_id.strip() or not payload.identity_id.strip() or not payload.run_id.strip():
        raise ValueError("user_id, run_id, and identity_id are required")
    member = canonical_queue_member(payload.identity_id.strip(), payload.user_id.strip())
    score = scheduled_score()
    result = _eval(
        redis_client,
        _ENQUEUE_SCHEDULED_LUA,
        [queue_name, queue_meta_key(queue_name)],
        [member, score, crawl_trigger_to_json(payload), max(1, int(max_depth))],
    )
    code = int(result)
    if code == 1:
        return "enqueued"
    if code == -1:
        return "queue_full"
    return "duplicate"


def enqueue_manual_trigger(redis_client, queue_name: str, payload) -> tuple[str, str]:
    """Insert a manual trigger or promote a queued scheduled trigger.

    Returns (outcome, run_id) where outcome is one of added, promoted, manual_duplicate.
    """
    if not payload.user_id.strip() or not payload.identity_id.strip() or not payload.run_id.strip():
        raise ValueError("user_id, run_id, and identity_id are required")
    member = canonical_queue_member(payload.identity_id.strip(), payload.user_id.strip())
    raw_result = _eval(
        redis_client,
        _ENQUEUE_OR_PROMOTE_LUA,
        [queue_name, queue_meta_key(queue_name)],
        [
            member,
            manual_score(),
            crawl_trigger_to_json(payload),
            SCHEDULED_SCORE_OFFSET_MS,
            MANUAL_SOURCE,
        ],
    )
    outcome = _decode(raw_result[0])
    run_id = _decode(raw_result[1]) if len(raw_result) > 1 else ""
    return str(outcome), str(run_id)


def enqueue_or_promote_trigger(redis_client, queue_name: str, payload) -> tuple[str, str]:
    return enqueue_manual_trigger(redis_client, queue_name, payload)


def pop_trigger(redis_client, queue_name: str):
    raw_result = _eval(
        redis_client,
        _POP_LUA,
        [queue_name, queue_meta_key(queue_name)],
        [],
    )
    if not raw_result:
        return None
    payload_raw = _decode(raw_result[1]) if len(raw_result) > 1 else ""
    if not payload_raw:
        return None
    return parse_crawl_trigger(str(payload_raw))


def _decode(value: Any) -> str:
    if isinstance(value, bytes):
        return value.decode("utf-8")
    return "" if value is None else str(value)
