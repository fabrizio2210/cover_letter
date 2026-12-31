from __future__ import annotations

import json
import unittest
from types import SimpleNamespace

from src.python.web_crawler.progress import publish_progress


class FakeRedis:
    def __init__(self):
        self.published = []

    def publish(self, channel, payload):
        self.published.append((channel, payload))


class PublishProgressTests(unittest.TestCase):
    def test_publishes_user_id_with_crawl_progress(self):
        redis_client = FakeRedis()
        config = SimpleNamespace(
            crawler_progress_channel_name="crawler_progress_channel",
            crawler_active_run_ttl_seconds=60,
        )

        publish_progress(
            redis_client,
            config,
            run_id="run-1",
            identity_id="identity-1",
            user_id="user-1",
            status="queued",
            workflow="queued",
            estimated_total=1,
            completed=0,
            started_at=None,
        )

        self.assertEqual(len(redis_client.published), 1)
        channel, raw_payload = redis_client.published[0]
        self.assertEqual(channel, "crawler_progress_channel")
        payload = json.loads(raw_payload)
        self.assertEqual(payload["run_id"], "run-1")
        self.assertEqual(payload["identity_id"], "identity-1")
        self.assertEqual(payload["user_id"], "user-1")


if __name__ == "__main__":
    unittest.main()
