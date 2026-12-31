from __future__ import annotations

import json
import unittest

from src.python.common import common_pb2
from src.python.web_crawler.workflow_messages import (
    crawl_progress_to_dict,
    job_update_event_to_json,
)


class JobUpdateEventSerializationTests(unittest.TestCase):
    def test_serializes_emitted_at_as_seconds_and_nanos_object(self):
        event = common_pb2.JobUpdateEvent(
            job_id="job-1",
            workflow_id="enrichment_retiring_jobs",
            workflow_run_id="run-1",
        )
        event.emitted_at.seconds = 1798398482
        event.emitted_at.nanos = 123000000

        payload = json.loads(job_update_event_to_json(event))

        self.assertEqual(payload["job_id"], "job-1")
        self.assertEqual(payload["workflow_id"], "enrichment_retiring_jobs")
        self.assertEqual(payload["workflow_run_id"], "run-1")
        self.assertEqual(payload["emitted_at"], {"seconds": 1798398482, "nanos": 123000000})

    def test_omits_emitted_at_when_unset(self):
        event = common_pb2.JobUpdateEvent(job_id="job-1")

        payload = json.loads(job_update_event_to_json(event))

        self.assertNotIn("emitted_at", payload)


class CrawlProgressSerializationTests(unittest.TestCase):
    def test_includes_user_id(self):
        payload = common_pb2.CrawlProgress(
            run_id="run-1",
            identity_id="identity-1",
            user_id="user-1",
            status="running",
            workflow="crawler_ycombinator",
        )

        serialized = crawl_progress_to_dict(payload)

        self.assertEqual(serialized["user_id"], "user-1")
        self.assertEqual(serialized["identity_id"], "identity-1")


if __name__ == "__main__":
    unittest.main()
