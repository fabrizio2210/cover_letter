from __future__ import annotations

import unittest
from datetime import datetime, timezone
from unittest.mock import patch

from bson import ObjectId

from src.python.web_crawler.config import CrawlerConfig
from src.python.web_crawler.scheduler.main import (
    SchedulerStatus,
    compute_next_tick,
    run_tick,
    validate_scheduler_config,
)


class FakeCollection:
    def __init__(self, docs):
        self.docs = docs

    def find_one(self, filter_doc):
        for doc in self.docs:
            if all(doc.get(k) == v for k, v in filter_doc.items()):
                return doc
        return None

    def find(self, *args, **kwargs):
        return list(self.docs)


class FakeDatabase:
    def __init__(self, collections):
        self.collections = collections

    def __getitem__(self, name):
        return self.collections[name]


class FakeMongo:
    def __init__(self, databases):
        self.databases = databases

    def __getitem__(self, name):
        return self.databases[name]

    def list_database_names(self):
        return list(self.databases.keys())


class FakeRedis:
    def __init__(self):
        self.keys = set()
        self.scores = {}
        self.enqueued = []

    def exists(self, key):
        return int(key in self.keys)

    def zscore(self, queue, member):
        return self.scores.get((queue, member))


class SchedulerTickTests(unittest.TestCase):
    def setUp(self):
        self.config = CrawlerConfig(
            mongo_host="mongodb://localhost:27017/",
            db_name="cover_letter_global",
            crawler_scheduler_enabled=True,
        )
        self.now = datetime(2026, 1, 1, 6, 0, tzinfo=timezone.utc)

    def test_next_tick_is_strictly_after_input(self):
        self.assertEqual(
            compute_next_tick("0 */6 * * *", self.now),
            datetime(2026, 1, 1, 12, 0, tzinfo=timezone.utc),
        )

    def test_invalid_config_is_rejected(self):
        bad = CrawlerConfig(
            mongo_host="x",
            db_name="cover_letter_global",
            crawler_scheduler_cron="not a cron",
        )
        with self.assertRaises(ValueError):
            validate_scheduler_config(bad)

    def test_env_disabled_skips_without_scanning(self):
        config = CrawlerConfig(
            mongo_host="x",
            db_name="cover_letter_global",
            crawler_scheduler_enabled=False,
        )
        status = SchedulerStatus(False, True, "0 */6 * * *")
        mongo = FakeMongo({})
        result = run_tick(config, mongo, FakeRedis(), status, now=self.now)
        self.assertEqual(result["status"], "skipped_env_disabled")
        self.assertEqual(status.last_tick_at, self.now)

    def test_scans_eligible_identities_and_skips_ineligible(self):
        valid_id = ObjectId()
        no_roles_id = ObjectId()
        disabled_id = ObjectId()
        active_id = ObjectId()
        queued_id = ObjectId()
        identities = [
            {"_id": valid_id, "roles": ["backend"]},
            {"_id": no_roles_id, "roles": []},
            {"_id": disabled_id, "roles": ["backend"], "scheduled_crawl_enabled": False},
            {"_id": active_id, "roles": ["backend"]},
            {"_id": queued_id, "roles": ["backend"]},
            {"_id": "invalid", "roles": ["backend"]},
        ]
        mongo = FakeMongo(
            {
                "cover_letter_global": {
                    "global_settings": FakeCollection([{"_id": "crawler_scheduler"}])
                },
                "cover_letter_user1": {"identities": FakeCollection(identities)},
                "cover_letter_": {"identities": FakeCollection([])},
            }
        )
        redis = FakeRedis()
        redis.keys.add(f"coverletter:crawler:active_identity:{active_id}")
        from src.python.web_crawler.trigger_queue import canonical_queue_member

        redis.scores[("crawler_trigger_queue", canonical_queue_member(str(queued_id), "user1"))] = 1
        status = SchedulerStatus(True, True, "0 */6 * * *")

        with patch(
            "src.python.web_crawler.scheduler.main.enqueue_scheduled_trigger",
            side_effect=lambda _r, _q, payload, max_depth=None: redis.enqueued.append(payload) or "enqueued",
        ):
            result = run_tick(self.config, mongo, redis, status, now=self.now)

        self.assertEqual(result["status"], "completed")
        self.assertEqual(result["scanned_databases"], 1)
        self.assertEqual(result["scanned_identities"], 6)
        self.assertEqual(result["enqueued"], 1)
        self.assertEqual(result["skipped_no_roles"], 1)
        self.assertEqual(result["skipped_disabled"], 1)
        self.assertEqual(result["skipped_already_running"], 1)
        self.assertEqual(result["skipped_already_queued"], 1)
        self.assertEqual(result["skipped_invalid"], 1)
        self.assertEqual(redis.enqueued[0].trigger_source, "scheduled")
        self.assertEqual(redis.enqueued[0].identity_id, str(valid_id))

    def test_queue_full_skips_enqueue_without_error(self):
        valid_id = ObjectId()
        mongo = FakeMongo(
            {
                "cover_letter_global": {
                    "global_settings": FakeCollection([{"_id": "crawler_scheduler"}])
                },
                "cover_letter_user1": {
                    "identities": FakeCollection([{"_id": valid_id, "roles": ["backend"]}])
                },
            }
        )
        status = SchedulerStatus(True, True, "0 */6 * * *")
        with patch(
            "src.python.web_crawler.scheduler.main.enqueue_scheduled_trigger",
            return_value="queue_full",
        ):
            result = run_tick(self.config, mongo, FakeRedis(), status, now=self.now)
        self.assertEqual(result["status"], "completed")
        self.assertEqual(result["enqueued"], 0)
        self.assertEqual(result["skipped_queue_full"], 1)
        self.assertEqual(result["errors"], 0)

    def test_global_disabled_skips_enumeration(self):
        mongo = FakeMongo(
            {
                "cover_letter_global": {
                    "global_settings": FakeCollection(
                        [{"_id": "crawler_scheduler", "scheduled_crawl_enabled": False}]
                    )
                }
            }
        )
        status = SchedulerStatus(True, True, "0 */6 * * *")
        result = run_tick(self.config, mongo, FakeRedis(), status, now=self.now)
        self.assertEqual(result["status"], "skipped_global_disabled")


if __name__ == "__main__":
    unittest.main()
