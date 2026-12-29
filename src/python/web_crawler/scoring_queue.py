from __future__ import annotations

import json
import time
from typing import Any


def canonical_scoring_payload(payload: dict[str, Any]) -> str:
    """Return the canonical sorted-set member representation of a scoring message."""
    return json.dumps(payload, sort_keys=True, separators=(",", ":"), ensure_ascii=False)


def enqueue_scoring_job(
    redis_client,
    queue_name: str,
    payload: dict[str, Any],
    *,
    now_ms: int | None = None,
) -> bool:
    """Add a scoring message unless an identical message is already queued.

    Returns True when the message was added and False when it was a duplicate.
    """
    member = canonical_scoring_payload(payload)
    score_ms = int(now_ms) if now_ms is not None else int(time.time() * 1000)
    added = redis_client.zadd(queue_name, {member: score_ms}, nx=True)
    return bool(added)
