from __future__ import annotations

import unittest
from datetime import datetime, timezone

from src.python.web_crawler.config import CrawlerConfig
from src.python.web_crawler.serper_guard import (
    SERPER_FAILURES_KEY,
    SerperCallDenied,
    SerperGuard,
    serper_daily_key,
)


class FakeGuardRedis:
    def __init__(self):
        self.daily = {}
        self.open = False
        self.failures = 0
        self.deleted = []
        self.raise_on_eval = False

    def eval(self, script, numkeys, *args):
        if self.raise_on_eval:
            raise RuntimeError("redis down")
        if "circuit_open" in script:
            day_key, _open_key, budget, _ttl = args
            if self.open:
                return [0, 60000, "circuit_open"]
            count = self.daily.get(day_key, 0)
            if count >= int(budget):
                return [0, 60000, "budget_exhausted"]
            self.daily[day_key] = count + 1
            return [1, 0, "ok"]
        threshold = int(args[2])
        self.failures += 1
        if self.failures >= threshold:
            self.open = True
            self.failures = 0
        return self.failures

    def delete(self, key):
        self.deleted.append(key)
        if key == SERPER_FAILURES_KEY:
            self.failures = 0


class SerperGuardTests(unittest.TestCase):
    def _config(self, **overrides):
        values = {
            "mongo_host": "mongodb://localhost:27017/",
            "db_name": "cover_letter",
            "serper_daily_call_budget": 2,
            "serper_circuit_breaker_failure_threshold": 2,
            "serper_circuit_breaker_cooldown_seconds": 60,
        }
        values.update(overrides)
        return CrawlerConfig(**values)

    def test_daily_budget_and_utc_rollover(self):
        redis_client = FakeGuardRedis()
        now = [datetime(2026, 1, 1, 23, 59, tzinfo=timezone.utc)]
        guard = SerperGuard(redis_client, self._config(), now_fn=lambda: now[0])

        guard.reserve_call()
        guard.reserve_call()
        with self.assertRaises(SerperCallDenied) as denied:
            guard.reserve_call()
        self.assertEqual(denied.exception.reason, "budget_exhausted")
        self.assertGreater(denied.exception.retry_after_seconds, 0)
        self.assertEqual(redis_client.daily[serper_daily_key(now[0])], 2)

        now[0] = datetime(2026, 1, 2, 0, 1, tzinfo=timezone.utc)
        guard.reserve_call()
        self.assertEqual(redis_client.daily[serper_daily_key(now[0])], 1)

    def test_circuit_breaker_opens_and_resets(self):
        redis_client = FakeGuardRedis()
        guard = SerperGuard(redis_client, self._config())
        guard.reserve_call()
        guard.record_failure()
        guard.record_failure()
        self.assertTrue(redis_client.open)
        with self.assertRaises(SerperCallDenied) as denied:
            guard.reserve_call()
        self.assertEqual(denied.exception.reason, "circuit_open")

        guard.record_success()
        self.assertIn(SERPER_FAILURES_KEY, redis_client.deleted)

    def test_redis_error_fails_closed(self):
        redis_client = FakeGuardRedis()
        redis_client.raise_on_eval = True
        guard = SerperGuard(redis_client, self._config())
        with self.assertRaises(SerperCallDenied) as denied:
            guard.reserve_call()
        self.assertEqual(denied.exception.reason, "guard_unavailable")


if __name__ == "__main__":
    unittest.main()
