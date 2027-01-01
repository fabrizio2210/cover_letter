from __future__ import annotations

import unittest

from src.python.common import common_pb2
from src.python.web_crawler.active_runs import (
    ACTIVE_RUNS_KEY,
    active_identity_key,
    active_workflows_key,
    complete_active_workflow,
    crawl_cooldown_key,
)
from src.python.web_crawler.trigger_queue import enqueue_scheduled_trigger


class RecordingRedis:
    def __init__(self, result=1):
        self.result = result
        self.calls = []

    def eval(self, script, numkeys, *args):
        self.calls.append((script, numkeys, args))
        return self.result


def scheduled_payload():
    return common_pb2.CrawlTriggerQueuePayload(
        user_id="user-1",
        run_id="run-1",
        identity_id="identity-1",
        trigger_source="scheduled",
    )


class ScheduledTriggerQueueCapTests(unittest.TestCase):
    def test_reports_enqueued_duplicate_and_queue_full(self):
        for result, expected in ((1, "enqueued"), (0, "duplicate"), (-1, "queue_full")):
            redis_client = RecordingRedis(result=result)
            outcome = enqueue_scheduled_trigger(
                redis_client,
                "crawler_trigger_queue",
                scheduled_payload(),
                max_depth=7,
            )
            self.assertEqual(outcome, expected)
            _, numkeys, args = redis_client.calls[0]
            self.assertEqual(numkeys, 2)
            self.assertEqual(int(args[-1]), 7)

    def test_rejects_payload_missing_required_fields(self):
        payload = common_pb2.CrawlTriggerQueuePayload(user_id="", run_id="run", identity_id="id")
        with self.assertRaises(ValueError):
            enqueue_scheduled_trigger(RecordingRedis(), "crawler_trigger_queue", payload)


class CompletionCooldownTests(unittest.TestCase):
    def test_final_workflow_completion_sets_cooldown_key(self):
        redis_client = RecordingRedis(result=1)
        complete_active_workflow(
            redis_client,
            run_id="run-1",
            identity_id="identity-1",
            workflow_run_id="workflow-run-1",
            cooldown_seconds=1800,
        )
        _, numkeys, args = redis_client.calls[0]
        self.assertEqual(numkeys, 4)
        self.assertEqual(
            args[:4],
            (
                ACTIVE_RUNS_KEY,
                active_identity_key("identity-1"),
                active_workflows_key("run-1"),
                crawl_cooldown_key("identity-1"),
            ),
        )
        self.assertEqual(args[4], "workflow-run-1")
        self.assertEqual(args[5], "run-1")
        self.assertEqual(int(args[6]), 1800 * 1000)

    def test_missing_fields_skip_redis(self):
        redis_client = RecordingRedis()
        complete_active_workflow(
            redis_client,
            run_id="",
            identity_id="identity-1",
            workflow_run_id="workflow-run-1",
        )
        self.assertEqual(redis_client.calls, [])


if __name__ == "__main__":
    unittest.main()
