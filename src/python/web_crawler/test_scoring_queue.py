from __future__ import annotations

import json
import unittest

from src.python.web_crawler.scoring_queue import (
    canonical_scoring_payload,
    enqueue_scoring_job,
)


class FakeSortedSetRedis:
    def __init__(self, added=1):
        self.added = added
        self.calls = []

    def zadd(self, queue_name, mapping, *, nx=False):
        self.calls.append((queue_name, mapping, nx))
        return self.added


class ScoringQueueTests(unittest.TestCase):
    def test_canonical_payload_sorts_keys_and_removes_whitespace(self):
        payload = {"user_id": "user-1", "job_id": "job-1", "identity_id": "identity-1"}

        canonical = canonical_scoring_payload(payload)

        self.assertEqual(
            canonical,
            '{"identity_id":"identity-1","job_id":"job-1","user_id":"user-1"}',
        )
        self.assertEqual(json.loads(canonical), payload)

    def test_enqueue_uses_zadd_nx_with_millisecond_score(self):
        redis_client = FakeSortedSetRedis(added=1)
        payload = {"job_id": "job-1", "user_id": "user-1", "identity_id": "identity-1"}

        added = enqueue_scoring_job(
            redis_client,
            "job_scoring_queue",
            payload,
            now_ms=1767000000123,
        )

        self.assertTrue(added)
        self.assertEqual(len(redis_client.calls), 1)
        queue_name, mapping, nx = redis_client.calls[0]
        self.assertEqual(queue_name, "job_scoring_queue")
        self.assertTrue(nx)
        self.assertEqual(
            mapping,
            {
                '{"identity_id":"identity-1","job_id":"job-1","user_id":"user-1"}': 1767000000123,
            },
        )

    def test_enqueue_reports_duplicate_when_zadd_returns_zero(self):
        redis_client = FakeSortedSetRedis(added=0)

        added = enqueue_scoring_job(
            redis_client,
            "job_scoring_queue",
            {"job_id": "job-1", "user_id": "user-1", "identity_id": "identity-1"},
            now_ms=1000,
        )

        self.assertFalse(added)


if __name__ == "__main__":
    unittest.main()
