from __future__ import annotations

import unittest
from datetime import datetime, timezone

import httpx

from src.python.ai_scorer.decision_api.providers import (
    GeminiDecisionsProvider,
    ProviderUsage,
)
from src.python.ai_scorer.decision_api.types import JobBatch
from src.python.ai_scorer import ai_scorer as ai_scorer_module
from src.python.ai_scorer.gemini_budget import (
    GeminiBudgetExceeded,
    GeminiBudgetGuard,
    gemini_request_key,
    gemini_token_key,
    resolve_gemini_daily_request_limit,
    resolve_gemini_daily_token_limit,
)


class FakeBudgetRedis:
    def __init__(self):
        self.values = {}
        self.raise_error = False

    def eval(self, script, numkeys, *args):
        if self.raise_error:
            raise RuntimeError("redis down")
        if "INCRBY" in script:
            key = args[0]
            added = int(args[1])
            self.values[key] = self.values.get(key, 0) + added
            return self.values[key]
        request_key, token_key = args[0], args[1]
        request_limit = int(args[2])
        token_limit = int(args[3])
        mutating = "INCR" in script
        if self.values.get(request_key, 0) >= request_limit:
            return [0, 60000, "request_budget_exhausted"]
        if self.values.get(token_key, 0) >= token_limit:
            return [0, 60000, "token_budget_exhausted"]
        if mutating:
            self.values[request_key] = self.values.get(request_key, 0) + 1
        return [1, 0, "ok"]


class GeminiBudgetGuardTests(unittest.TestCase):
    def test_daily_request_budget_and_utc_rollover(self):
        redis_client = FakeBudgetRedis()
        clock = [datetime(2026, 1, 1, 23, 59, tzinfo=timezone.utc)]
        guard = GeminiBudgetGuard(
            redis_client,
            request_limit=2,
            token_limit=1000,
            now_fn=lambda: clock[0],
        )

        guard.reserve_request()
        guard.reserve_request()
        with self.assertRaises(GeminiBudgetExceeded) as denied:
            guard.reserve_request()
        self.assertEqual(denied.exception.reason, "request_budget_exhausted")
        self.assertGreater(denied.exception.retry_after_seconds, 0)
        self.assertEqual(redis_client.values[gemini_request_key(clock[0])], 2)

        clock[0] = datetime(2026, 1, 2, 0, 1, tzinfo=timezone.utc)
        guard.reserve_request()
        self.assertEqual(redis_client.values[gemini_request_key(clock[0])], 1)

    def test_daily_token_budget_blocks_future_requests(self):
        redis_client = FakeBudgetRedis()
        clock = [datetime(2026, 1, 1, 12, 0, tzinfo=timezone.utc)]
        guard = GeminiBudgetGuard(
            redis_client,
            request_limit=100,
            token_limit=1000,
            now_fn=lambda: clock[0],
        )
        guard.reserve_request()
        guard.record_usage(ProviderUsage(total_tokens=1001))
        self.assertEqual(redis_client.values[gemini_token_key(clock[0])], 1001)

        blocked, retry_after = guard.check_blocked()
        self.assertTrue(blocked)
        self.assertGreater(retry_after, 0)
        with self.assertRaises(GeminiBudgetExceeded) as denied:
            guard.reserve_request()
        self.assertEqual(denied.exception.reason, "token_budget_exhausted")

        clock[0] = datetime(2026, 1, 2, 1, 0, tzinfo=timezone.utc)
        blocked, _ = guard.check_blocked()
        self.assertFalse(blocked)

    def test_redis_error_fails_closed(self):
        redis_client = FakeBudgetRedis()
        redis_client.raise_error = True
        guard = GeminiBudgetGuard(redis_client)
        with self.assertRaises(GeminiBudgetExceeded) as denied:
            guard.reserve_request()
        self.assertEqual(denied.exception.reason, "budget_guard_unavailable")
        blocked, retry_after = guard.check_blocked()
        self.assertTrue(blocked)
        self.assertEqual(retry_after, 30)
        guard.record_tokens(10)

    def test_env_resolvers_validate_positive_integers(self):
        self.assertEqual(resolve_gemini_daily_request_limit(None), 500)
        self.assertEqual(resolve_gemini_daily_token_limit(""), 2_000_000)
        self.assertEqual(resolve_gemini_daily_request_limit("7"), 7)
        for resolver in (resolve_gemini_daily_request_limit, resolve_gemini_daily_token_limit):
            for value in ("0", "-1", "abc"):
                with self.subTest(resolver=resolver.__name__, value=value):
                    with self.assertRaises(ValueError):
                        resolver(value)


class GuardedProviderTests(unittest.TestCase):
    def _batch(self):
        return JobBatch(
            job_fingerprint="",
            fingerprint_basis="",
            title="Engineer",
            location="Remote",
            description="Desc",
            input_basis="full_document",
            preferences=[],
        )

    def test_before_request_called_per_attempt_and_usage_recorded(self):
        calls = {"before": 0, "usage": []}
        attempts = {"count": 0}
        real_client = httpx.Client

        def before_request():
            calls["before"] += 1

        def on_usage(usage):
            calls["usage"].append(usage.total_tokens)

        def handler(request):
            attempts["count"] += 1
            if attempts["count"] == 1:
                return httpx.Response(503, json={"error": "unavailable"})
            return httpx.Response(
                200,
                json={"answers": {}, "usage": {"total_input_tokens": 4, "total_output_tokens": 6}},
            )

        client = real_client(transport=httpx.MockTransport(handler))
        provider = GeminiDecisionsProvider(
            "gemini-decision-2",
            api_key="secret",
            max_retries=2,
            backoff_seconds=0.1,
            client=client,
            sleep=lambda _: None,
            before_request=before_request,
            on_usage=on_usage,
        )
        provider.score_batch(self._batch())
        self.assertEqual(attempts["count"], 2)
        self.assertEqual(calls["before"], 2)
        self.assertEqual(calls["usage"], [10])

    def test_budget_denial_does_not_retry(self):
        attempts = {"count": 0}
        real_client = httpx.Client

        def handler(request):
            attempts["count"] += 1
            return httpx.Response(200, json={"answers": {}})

        def before_request():
            raise GeminiBudgetExceeded("request_budget_exhausted", 60)

        client = real_client(transport=httpx.MockTransport(handler))
        provider = GeminiDecisionsProvider(
            "gemini-decision-2",
            api_key="secret",
            max_retries=3,
            backoff_seconds=0.1,
            client=client,
            sleep=lambda _: None,
            before_request=before_request,
        )
        with self.assertRaises(GeminiBudgetExceeded):
            provider.score_batch(self._batch())
        self.assertEqual(attempts["count"], 0)


class BackpressureAndRequeueTests(unittest.TestCase):
    def test_backpressure_delay_caps_retry_after(self):
        class BlockedGuard:
            def __init__(self, blocked, retry_after):
                self.blocked = blocked
                self.retry_after = retry_after

            def check_blocked(self):
                return self.blocked, self.retry_after

        self.assertEqual(ai_scorer_module.gemini_budget_backpressure_delay(None), 0.0)
        self.assertEqual(
            ai_scorer_module.gemini_budget_backpressure_delay(BlockedGuard(False, 0)), 0.0
        )
        self.assertEqual(
            ai_scorer_module.gemini_budget_backpressure_delay(BlockedGuard(True, 500)), 30.0
        )
        self.assertEqual(
            ai_scorer_module.gemini_budget_backpressure_delay(BlockedGuard(True, 0)), 1.0
        )

    def test_requeue_deferred_item_uses_canonical_payload_and_zadd_nx(self):
        class FakeRedis:
            def __init__(self):
                self.calls = []

            def zadd(self, key, mapping, nx=False):
                self.calls.append((key, mapping, nx))

        redis_client = FakeRedis()
        ok = ai_scorer_module.requeue_deferred_scoring_item(
            redis_client,
            "job_scoring_queue",
            {
                "job_id": "job-1",
                "user_id": "user-1",
                "identity_id": "identity-1",
                "raw_payload": '{"identity_id":"identity-1","job_id":"job-1","user_id":"user-1"}',
            },
        )
        self.assertTrue(ok)
        self.assertEqual(len(redis_client.calls), 1)
        key, mapping, nx = redis_client.calls[0]
        self.assertEqual(key, "job_scoring_queue")
        self.assertTrue(nx)
        self.assertEqual(
            list(mapping.keys()),
            ['{"identity_id":"identity-1","job_id":"job-1","user_id":"user-1"}'],
        )

        fallback_redis = FakeRedis()
        ok = ai_scorer_module.requeue_deferred_scoring_item(
            fallback_redis,
            "job_scoring_queue",
            {"job_id": "job-2", "user_id": "user-2", "identity_id": "identity-2"},
        )
        self.assertTrue(ok)
        member = list(fallback_redis.calls[0][1].keys())[0]
        self.assertEqual(member, '{"identity_id":"identity-2","job_id":"job-2","user_id":"user-2"}')


if __name__ == "__main__":
    unittest.main()
