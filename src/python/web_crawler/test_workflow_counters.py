from __future__ import annotations

import unittest
from datetime import datetime, timezone
from unittest.mock import Mock, patch

from src.python.web_crawler.config import CrawlerConfig
from src.python.web_crawler.workflow_counters import (
    DISCOVERED_COMPANIES_BY_WORKFLOW_FIELD,
    INSERTED_COMPANIES_BY_WORKFLOW_FIELD,
    INSERTED_JOBS_BY_WORKFLOW_FIELD,
    LAST_RUNS_DOC_ID,
    LAST_RUNS_HISTORY_LIMIT,
    UPDATED_COMPANIES_BY_WORKFLOW_FIELD,
    UPDATED_JOBS_BY_WORKFLOW_FIELD,
    WORKFLOW_COUNTERS_DOC_ID,
    WORKFLOW_COUNTERS_FIELD,
    increment_discovered_jobs_counter,
    record_workflow_run,
)


def _make_config() -> CrawlerConfig:
    return CrawlerConfig(mongo_host="mongodb://localhost:27017/", db_name="cover_letter")


class WorkflowCountersTests(unittest.TestCase):
    def test_increment_discovered_jobs_counter_updates_stats_document(self):
        config = _make_config()
        fake_collection = Mock()
        fake_database = {"stats": fake_collection}

        with patch("src.python.web_crawler.workflow_counters.get_database", return_value=fake_database):
            increment_discovered_jobs_counter(
                config,
                workflow_id="crawler_levelsfyi",
                delta=3,
            )

        fake_collection.update_one.assert_called_once_with(
            {"_id": WORKFLOW_COUNTERS_DOC_ID},
            {"$inc": {f"{WORKFLOW_COUNTERS_FIELD}.crawler_levelsfyi": 3}},
            upsert=True,
        )

    def test_increment_discovered_jobs_counter_skips_non_positive_delta(self):
        config = _make_config()
        fake_collection = Mock()
        fake_database = {"stats": fake_collection}

        with patch("src.python.web_crawler.workflow_counters.get_database", return_value=fake_database):
            increment_discovered_jobs_counter(config, workflow_id="crawler_4dayweek", delta=0)
            increment_discovered_jobs_counter(config, workflow_id="crawler_4dayweek", delta=-1)

        fake_collection.update_one.assert_not_called()

    def test_record_workflow_run_persists_split_cumulative_and_last_run(self):
        config = _make_config()
        fake_collection = Mock()
        fake_database = {"stats": fake_collection}
        started = datetime(2026, 1, 2, 10, 0, 0, tzinfo=timezone.utc)
        finished = datetime(2026, 1, 2, 10, 0, 5, tzinfo=timezone.utc)

        with patch("src.python.web_crawler.workflow_counters.get_database", return_value=fake_database):
            record_workflow_run(
                config,
                workflow_id="crawler_4dayweek",
                run_id="run-1",
                workflow_run_id="wf-1",
                status="completed",
                started_at=started,
                finished_at=finished,
                inserted_jobs=2,
                updated_jobs=3,
                inserted_companies=1,
                updated_companies=4,
                skipped=5,
                failed=1,
            )

        cumulative_call, last_run_call = fake_collection.update_one.call_args_list
        self.assertEqual(cumulative_call.args[0], {"_id": WORKFLOW_COUNTERS_DOC_ID})
        self.assertEqual(
            cumulative_call.args[1],
            {
                "$inc": {
                    f"{WORKFLOW_COUNTERS_FIELD}.crawler_4dayweek": 5,
                    f"{INSERTED_JOBS_BY_WORKFLOW_FIELD}.crawler_4dayweek": 2,
                    f"{UPDATED_JOBS_BY_WORKFLOW_FIELD}.crawler_4dayweek": 3,
                    f"{DISCOVERED_COMPANIES_BY_WORKFLOW_FIELD}.crawler_4dayweek": 5,
                    f"{INSERTED_COMPANIES_BY_WORKFLOW_FIELD}.crawler_4dayweek": 1,
                    f"{UPDATED_COMPANIES_BY_WORKFLOW_FIELD}.crawler_4dayweek": 4,
                }
            },
        )
        self.assertEqual(cumulative_call.kwargs, {"upsert": True})

        self.assertEqual(last_run_call.args[0], {"_id": LAST_RUNS_DOC_ID})
        update = last_run_call.args[1]
        entry = update["$set"]["last_completed_by_workflow.crawler_4dayweek"]
        self.assertEqual(entry["run_id"], "run-1")
        self.assertEqual(entry["workflow_run_id"], "wf-1")
        self.assertEqual(entry["status"], "completed")
        self.assertEqual(entry["duration_ms"], 5000)
        self.assertEqual(entry["inserted_jobs"], 2)
        self.assertEqual(entry["updated_jobs"], 3)
        self.assertEqual(entry["discovered_jobs"], 5)
        self.assertEqual(entry["inserted_companies"], 1)
        self.assertEqual(entry["updated_companies"], 4)
        self.assertEqual(entry["discovered_companies"], 5)
        self.assertEqual(entry["skipped"], 5)
        self.assertEqual(entry["failed"], 1)
        push = update["$push"]["history_by_workflow.crawler_4dayweek"]
        self.assertEqual(push["$each"], [entry])
        self.assertEqual(push["$slice"], -LAST_RUNS_HISTORY_LIMIT)
        self.assertEqual(last_run_call.kwargs, {"upsert": True})

    def test_record_workflow_run_company_only_workflow_uses_company_legacy_delta(self):
        config = _make_config()
        fake_collection = Mock()
        fake_database = {"stats": fake_collection}

        with patch("src.python.web_crawler.workflow_counters.get_database", return_value=fake_database):
            record_workflow_run(
                config,
                workflow_id="crawler_ycombinator",
                run_id="run-1",
                workflow_run_id="wf-1",
                status="completed",
                inserted_companies=4,
                updated_companies=1,
            )

        cumulative_update = fake_collection.update_one.call_args_list[0].args[1]["$inc"]
        self.assertEqual(cumulative_update[f"{WORKFLOW_COUNTERS_FIELD}.crawler_ycombinator"], 5)
        self.assertNotIn(
            f"{INSERTED_JOBS_BY_WORKFLOW_FIELD}.crawler_ycombinator", cumulative_update
        )
        self.assertEqual(
            cumulative_update[f"{INSERTED_COMPANIES_BY_WORKFLOW_FIELD}.crawler_ycombinator"], 4
        )

    def test_record_workflow_run_failed_only_appends_history(self):
        config = _make_config()
        fake_collection = Mock()
        fake_database = {"stats": fake_collection}

        with patch("src.python.web_crawler.workflow_counters.get_database", return_value=fake_database):
            record_workflow_run(
                config,
                workflow_id="crawler_ats_job_extraction",
                run_id="run-2",
                workflow_run_id="wf-2",
                status="failed",
                reason="run_failed",
            )

        fake_collection.update_one.assert_called_once()
        call = fake_collection.update_one.call_args
        self.assertEqual(call.args[0], {"_id": LAST_RUNS_DOC_ID})
        self.assertNotIn("$set", call.args[1])
        push = call.args[1]["$push"]["history_by_workflow.crawler_ats_job_extraction"]
        entry = push["$each"][0]
        self.assertEqual(entry["status"], "failed")
        self.assertEqual(entry["reason"], "run_failed")
        self.assertEqual(push["$slice"], -LAST_RUNS_HISTORY_LIMIT)


if __name__ == "__main__":
    unittest.main()
