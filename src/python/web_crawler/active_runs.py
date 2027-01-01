from __future__ import annotations

import json
import logging
import time
from typing import Any, Iterable

logger = logging.getLogger(__name__)

ACTIVE_RUNS_KEY = "coverletter:crawler:active_runs"
CRAWL_COOLDOWN_KEY_PREFIX = "coverletter:crawler:cooldown:"

_REFRESH_LUA = """
if redis.call('EXISTS', KEYS[3]) == 1 then
  redis.call('EXPIRE', KEYS[3], ARGV[4])
end
if redis.call('GET', KEYS[2]) == ARGV[1] then
  redis.call('EXPIRE', KEYS[2], ARGV[4])
end
local raw = redis.call('HGET', KEYS[1], ARGV[1])
if raw then
  local ok, decoded = pcall(cjson.decode, raw)
  if ok and decoded then
    decoded.updated_at = tonumber(ARGV[3])
    redis.call('HSET', KEYS[1], ARGV[1], cjson.encode(decoded))
  end
end
return 1
"""

_TERMINAL_LUA = """
local exists = redis.call('EXISTS', KEYS[3])
if exists == 1 then
  redis.call('SREM', KEYS[3], ARGV[1])
  if redis.call('SCARD', KEYS[3]) > 0 then
    return 0
  end
  redis.call('DEL', KEYS[3])
  redis.call('SET', KEYS[4], '1', 'PX', ARGV[3])
end
if redis.call('GET', KEYS[2]) == ARGV[2] then
  redis.call('DEL', KEYS[2])
end
redis.call('HDEL', KEYS[1], ARGV[2])
return 1
"""

_REMOVE_WORKFLOWS_LUA = """
local removed = 0
for i = 3, #ARGV do
  removed = removed + redis.call('SREM', KEYS[2], ARGV[i])
end
if redis.call('EXISTS', KEYS[2]) == 0 or redis.call('SCARD', KEYS[2]) == 0 then
  redis.call('DEL', KEYS[2])
  if redis.call('GET', KEYS[3]) == ARGV[1] then
    redis.call('DEL', KEYS[3])
  end
  redis.call('HDEL', KEYS[1], ARGV[1])
end
return removed
"""


def active_identity_key(identity_id: str) -> str:
    return f"coverletter:crawler:active_identity:{identity_id}"


def active_workflows_key(run_id: str) -> str:
    return f"coverletter:crawler:active_run:{run_id}:workflows"


def crawl_cooldown_key(identity_id: str) -> str:
    return f"{CRAWL_COOLDOWN_KEY_PREFIX}{identity_id}"


def _decode(value: Any) -> str:
    if isinstance(value, bytes):
        return value.decode("utf-8")
    return "" if value is None else str(value)


def now_ms() -> int:
    return int(time.time() * 1000)


def claim_identity(redis_client, identity_id: str, run_id: str, ttl_seconds: int) -> bool:
    return bool(
        redis_client.set(
            active_identity_key(identity_id),
            run_id,
            nx=True,
            ex=max(1, int(ttl_seconds)),
        )
    )


def release_identity(redis_client, identity_id: str, run_id: str) -> None:
    key = active_identity_key(identity_id)
    if _decode(redis_client.get(key)) == run_id:
        redis_client.delete(key)


def register_active_run(
    redis_client,
    *,
    run_id: str,
    identity_id: str,
    user_id: str,
    workflow_run_ids: Iterable[str],
    ttl_seconds: int,
    started_at_ms: int | None = None,
) -> None:
    ttl = max(1, int(ttl_seconds))
    workflow_ids = [wid for wid in workflow_run_ids if wid]
    started = now_ms() if started_at_ms is None else started_at_ms
    record = {
        "run_id": run_id,
        "identity_id": identity_id,
        "user_id": user_id,
        "started_at": started,
        "updated_at": started,
    }
    pipe = redis_client.pipeline(transaction=True)
    if workflow_ids:
        pipe.sadd(active_workflows_key(run_id), *workflow_ids)
        pipe.expire(active_workflows_key(run_id), ttl)
    pipe.hset(ACTIVE_RUNS_KEY, run_id, json.dumps(record, separators=(",", ":")))
    pipe.execute()


def cleanup_unpushed_workflows(
    redis_client,
    *,
    run_id: str,
    identity_id: str,
    workflow_run_ids: Iterable[str],
) -> None:
    ids = [wid for wid in workflow_run_ids if wid]
    redis_client.eval(
        _REMOVE_WORKFLOWS_LUA,
        3,
        ACTIVE_RUNS_KEY,
        active_workflows_key(run_id),
        active_identity_key(identity_id),
        run_id,
        *ids,
    )


def refresh_active_run(
    redis_client,
    *,
    run_id: str,
    identity_id: str,
    ttl_seconds: int,
) -> None:
    if not run_id or not identity_id:
        return
    try:
        redis_client.eval(
            _REFRESH_LUA,
            3,
            ACTIVE_RUNS_KEY,
            active_identity_key(identity_id),
            active_workflows_key(run_id),
            run_id,
            identity_id,
            now_ms(),
            max(1, int(ttl_seconds)),
        )
    except Exception as exc:
        logger.warning("failed to refresh active crawl state for run %s: %s", run_id, exc)


def complete_active_workflow(
    redis_client,
    *,
    run_id: str,
    identity_id: str,
    workflow_run_id: str,
    cooldown_seconds: int = 1800,
) -> None:
    if not run_id or not identity_id or not workflow_run_id:
        return
    try:
        redis_client.eval(
            _TERMINAL_LUA,
            4,
            ACTIVE_RUNS_KEY,
            active_identity_key(identity_id),
            active_workflows_key(run_id),
            crawl_cooldown_key(identity_id),
            workflow_run_id,
            run_id,
            max(1, int(cooldown_seconds)) * 1000,
        )
    except Exception as exc:
        logger.warning("failed to release active crawl state for run %s: %s", run_id, exc)


def prune_stale_active_runs(redis_client) -> int:
    raw_entries = redis_client.hgetall(ACTIVE_RUNS_KEY) or {}
    stale_runs: list[str] = []
    for raw_run_id, raw_record in raw_entries.items():
        run_id = _decode(raw_run_id)
        record_raw = _decode(raw_record)
        try:
            record = json.loads(record_raw) if record_raw else {}
        except Exception:
            record = {}
        identity_id = str(record.get("identity_id") or "")
        if not identity_id or not run_id:
            stale_runs.append(run_id)
            continue
        workflows_present = bool(redis_client.exists(active_workflows_key(run_id)))
        identity_owner = _decode(redis_client.get(active_identity_key(identity_id)))
        if not workflows_present or identity_owner != run_id:
            stale_runs.append(run_id)
    if stale_runs:
        redis_client.hdel(ACTIVE_RUNS_KEY, *stale_runs)
    return len(raw_entries) - len(stale_runs)


def active_run_count(redis_client, *, prune: bool = True) -> int:
    if prune:
        return prune_stale_active_runs(redis_client)
    return int(redis_client.hlen(ACTIVE_RUNS_KEY) or 0)
