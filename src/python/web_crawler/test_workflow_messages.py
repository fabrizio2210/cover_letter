from __future__ import annotations

import json
import unittest

from src.python.ai_querier import common_pb2
from src.python.web_crawler.workflow_messages import job_update_event_to_json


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


if __name__ == "__main__":
    unittest.main()
