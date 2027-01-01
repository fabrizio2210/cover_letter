from __future__ import annotations

import json
import unittest

from src.python.web_crawler.config import CrawlerConfig
from src.python.web_crawler.crawler_4dayweek import workflow as fourdayweek_workflow
from src.python.web_crawler.crawler_levelsfyi import workflow as levelsfyi_workflow
from src.python.web_crawler.workflow_utils import emit_enrichment_events


class FakeRedis:
    def __init__(self):
        self.rpush_calls: list[tuple[str, str]] = []

    def rpush(self, queue_name, payload):
        self.rpush_calls.append((queue_name, payload))


def _config() -> CrawlerConfig:
    return CrawlerConfig(mongo_host="mongodb://localhost:27017/", db_name="test")


class CompanyDiscoveryEventUserIDTests(unittest.TestCase):
    def assert_event_contains_user_id(
        self,
        queue_name: str,
        payloads: list[tuple[str, str]],
        expected_workflow_id: str,
    ) -> None:
        self.assertEqual(len(payloads), 1)
        self.assertEqual(payloads[0][0], queue_name)
        event = json.loads(payloads[0][1])
        self.assertEqual(event["workflow_id"], expected_workflow_id)
        self.assertEqual(event["identity_id"], "identity-1")
        self.assertEqual(event["company_id"], "company-1")
        self.assertEqual(event["user_id"], "user-1")

    def test_shared_emit_enrichment_events_includes_user_id(self):
        redis_client = FakeRedis()
        config = _config()

        emit_enrichment_events(
            redis_client,
            config,
            run_id="run-1",
            workflow_run_id="workflow-run-1",
            workflow_id="crawler_hackernews",
            identity_id="identity-1",
            user_id="user-1",
            company_ids=["company-1"],
        )

        self.assert_event_contains_user_id(
            config.crawler_enrichment_ats_enrichment_queue_name,
            redis_client.rpush_calls,
            "crawler_hackernews",
        )

    def test_4dayweek_emit_enrichment_events_includes_user_id(self):
        redis_client = FakeRedis()
        config = _config()

        fourdayweek_workflow._emit_enrichment_events(
            redis_client,
            config,
            run_id="run-1",
            workflow_run_id="workflow-run-1",
            identity_id="identity-1",
            user_id="user-1",
            company_ids=["company-1"],
        )

        self.assert_event_contains_user_id(
            config.crawler_enrichment_ats_enrichment_queue_name,
            redis_client.rpush_calls,
            "crawler_4dayweek",
        )

    def test_levelsfyi_emit_enrichment_events_includes_user_id(self):
        redis_client = FakeRedis()
        config = _config()

        levelsfyi_workflow._emit_enrichment_events(
            redis_client,
            config,
            run_id="run-1",
            workflow_run_id="workflow-run-1",
            identity_id="identity-1",
            user_id="user-1",
            company_ids=["company-1"],
        )

        self.assert_event_contains_user_id(
            config.crawler_enrichment_ats_enrichment_queue_name,
            redis_client.rpush_calls,
            "crawler_levelsfyi",
        )


if __name__ == "__main__":
    unittest.main()
