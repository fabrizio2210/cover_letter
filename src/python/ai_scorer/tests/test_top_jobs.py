from __future__ import annotations

import unittest

from bson import ObjectId

from src.python.ai_scorer.ai_scorer import (
    ScoringRunManager,
    process_scoring_job,
)
from src.python.ai_scorer.top_jobs import (
    DEFAULT_TOP_JOBS_LIMIT,
    build_ordered_top_job_ids,
    rebuild_all_top_job_lists,
    rebuild_top_job_list,
    remove_job_from_all_user_top_lists,
    remove_job_from_top_lists,
    resolve_top_jobs_limit,
)
from src.python.ai_scorer.tests.test_ai_scorer import (
    FakeDecisionsProvider,
    FakeRedisClient,
)


class FakeCollection:
    def __init__(self, docs=None):
        self.docs = list(docs or [])
        self.database = None
        self.updated_filters = []
        self.indexes = []

    @staticmethod
    def _matches(doc, filter_doc):
        if not filter_doc:
            return True
        if "$or" in filter_doc:
            branches = filter_doc.get("$or") or []
            if not any(FakeCollection._matches(doc, branch) for branch in branches):
                return False
        for key, value in filter_doc.items():
            if key == "$or":
                continue
            if isinstance(value, dict):
                if "$in" in value:
                    if doc.get(key) not in value["$in"]:
                        return False
                    continue
                if "$nin" in value:
                    if doc.get(key) in value["$nin"]:
                        return False
                    continue
                if "$exists" in value:
                    exists = key in doc
                    if bool(value["$exists"]) != exists:
                        return False
                    continue
            current = doc.get(key)
            if isinstance(current, list) and not isinstance(value, (dict, list)):
                if value not in current:
                    return False
                continue
            if current != value:
                return False
        return True

    def find_one(self, filter_doc):
        for doc in self.docs:
            if self._matches(doc, filter_doc):
                return doc
        return None

    def find(self, filter_doc=None, projection=None):
        if not filter_doc:
            return list(self.docs)
        return [doc for doc in self.docs if self._matches(doc, filter_doc)]

    def distinct(self, field):
        values = []
        for doc in self.docs:
            value = doc.get(field)
            if value not in (None, "") and value not in values:
                values.append(value)
        return values

    def update_one(self, filter_doc, update_doc, upsert=False):
        self.updated_filters.append(filter_doc)
        existing = self.find_one(filter_doc)
        if existing is None:
            if not upsert:
                return None
            existing = {k: v for k, v in filter_doc.items() if k != "$or"}
            self.docs.append(existing)
        for key, value in update_doc.get("$set", {}).items():
            existing[key] = value
        for key, value in update_doc.get("$inc", {}).items():
            existing[key] = int(existing.get(key) or 0) + value
        return None

    def update_many(self, filter_doc, update_doc):
        for doc in self.docs:
            if not self._matches(doc, filter_doc):
                continue
            for key, value in update_doc.get("$set", {}).items():
                doc[key] = value
            for key, value in update_doc.get("$inc", {}).items():
                doc[key] = int(doc.get(key) or 0) + value
            if "$pull" in update_doc:
                for key, pull_value in update_doc["$pull"].items():
                    doc[key] = [item for item in (doc.get(key) or []) if item != pull_value]

    def delete_many(self, filter_doc):
        self.docs = [doc for doc in self.docs if not self._matches(doc, filter_doc)]

    def create_index(self, keys, unique=False, name=None):
        self.indexes.append((keys, unique, name))
        return name


def _score_doc(job_id, identity_id, score, *, met=1, status="scored", available=True):
    prefs = []
    for index in range(met):
        prefs.append(
            {
                "preference_key": f"p{index}",
                "preference_weight": 1.0,
                "score": int(score),
                "score_available": True,
            }
        )
    return {
        "job_id": str(job_id),
        "identity_id": str(identity_id),
        "preference_scores": prefs,
        "scoring_status": status,
        "weighted_score": float(score),
        "weighted_score_available": available,
    }


def _job_doc(job_id, *, updated_seconds=100, is_open=True):
    doc = {
        "_id": job_id,
        "title": "Engineer",
        "updated_at": {"seconds": updated_seconds, "nanos": 0},
    }
    if is_open is not True:
        doc["is_open"] = is_open
    return doc


class TopJobsUnitTests(unittest.TestCase):
    def test_resolve_top_jobs_limit_default_and_validation(self):
        self.assertEqual(resolve_top_jobs_limit(None), DEFAULT_TOP_JOBS_LIMIT)
        self.assertEqual(resolve_top_jobs_limit("25"), 25)
        for value in ("0", "-1", "abc"):
            with self.subTest(value=value), self.assertRaises(ValueError):
                resolve_top_jobs_limit(value)

    def test_build_ordered_top_job_ids_matches_api_sort_and_eligibility(self):
        identity_id = ObjectId()
        job_a = ObjectId()
        job_b = ObjectId()
        job_c = ObjectId()
        job_d = ObjectId()
        job_closed = ObjectId()

        score_docs = [
            _score_doc(job_a, identity_id, 4.0, met=1),
            _score_doc(job_b, identity_id, 4.0, met=2),
            _score_doc(job_c, identity_id, 5.0, met=1),
            _score_doc(job_d, identity_id, 4.0, met=1),
            _score_doc(job_closed, identity_id, 5.0, met=2),
        ]
        jobs_by_id = {
            str(job_a): _job_doc(job_a, updated_seconds=100),
            str(job_b): _job_doc(job_b, updated_seconds=100),
            str(job_c): _job_doc(job_c, updated_seconds=100),
            str(job_d): _job_doc(job_d, updated_seconds=200),
            str(job_closed): _job_doc(job_closed, updated_seconds=500, is_open=False),
        }

        ordered = build_ordered_top_job_ids(score_docs, jobs_by_id, limit=10)

        # c (5.0) first; b (4.0, 2 prefs met) before d (4.0, newer) before a (4.0).
        self.assertEqual(
            ordered,
            [str(job_c), str(job_b), str(job_d), str(job_a)],
        )
        self.assertNotIn(str(job_closed), ordered)

        limited = build_ordered_top_job_ids(score_docs, jobs_by_id, limit=2)
        self.assertEqual(limited, [str(job_c), str(job_b)])

    def test_rebuild_top_job_list_filters_and_increments_version(self):
        identity_id = str(ObjectId())
        job_open = ObjectId()
        job_closed = ObjectId()
        job_skipped = ObjectId()
        job_unavailable = ObjectId()
        job_missing = ObjectId()

        jobs = FakeCollection(
            docs=[
                _job_doc(job_open, is_open=True),
                _job_doc(job_closed, is_open=False),
                _job_doc(job_skipped),
                _job_doc(job_unavailable),
            ]
        )
        scores = FakeCollection(
            docs=[
                _score_doc(job_open, identity_id, 4.5),
                _score_doc(job_closed, identity_id, 5.0),
                _score_doc(job_skipped, identity_id, 5.0, status="skipped"),
                _score_doc(job_unavailable, identity_id, 5.0, available=False),
                _score_doc(job_missing, identity_id, 5.0),
                _score_doc(ObjectId(), "other-identity", 5.0),
            ]
        )
        top_lists = FakeCollection()
        top_lists.database = {"top-job-lists": top_lists}

        job_ids = rebuild_top_job_list(top_lists, jobs, scores, identity_id, limit=100)
        self.assertEqual(job_ids, [str(job_open)])
        stored = top_lists.find_one({"identity_id": identity_id})
        self.assertEqual(stored["job_ids"], [str(job_open)])
        self.assertEqual(stored["version"], 1)

        # Adding a higher-scored open job replaces the order and bumps version.
        job_new = ObjectId()
        jobs.docs.append(_job_doc(job_new))
        scores.docs.append(_score_doc(job_new, identity_id, 5.0))
        job_ids = rebuild_top_job_list(top_lists, jobs, scores, identity_id, limit=1)
        self.assertEqual(job_ids, [str(job_new)])
        stored = top_lists.find_one({"identity_id": identity_id})
        self.assertEqual(stored["version"], 2)

    def test_process_scoring_job_populates_materialized_top_list(self):
        company_id = ObjectId()
        job_id = ObjectId()
        identity_id = ObjectId()
        jobs = FakeCollection(
            docs=[
                {
                    "_id": job_id,
                    "company": company_id,
                    "title": "Platform Engineer",
                    "description": "distributed systems",
                    "location": "Remote",
                    "platform": "lever",
                }
            ]
        )
        companies = FakeCollection(docs=[{"_id": company_id, "name": "Acme"}])
        identities = FakeCollection(
            docs=[
                {
                    "_id": identity_id,
                    "name": "Fab",
                    "preferences": [
                        {"key": "remote", "guidance": "Remote", "weight": 2, "enabled": True},
                    ],
                }
            ]
        )
        score_docs = FakeCollection()
        top_lists = FakeCollection()
        user_db = {"top-job-lists": top_lists}
        score_docs.database = user_db
        manager = ScoringRunManager(jobs, companies, score_docs)
        provider = FakeDecisionsProvider(score_by_guidance={"Remote": 5})

        process_scoring_job(
            job_id=str(job_id),
            job_descriptions_col=jobs,
            companies_col=companies,
            identities_col=identities,
            job_preference_scores_col=score_docs,
            redis_client=FakeRedisClient(),
            scoring_progress_channel="ch",
            scoring_run_manager=manager,
            decision_provider=provider,
            test_mode=False,
            identity_id=str(identity_id),
            top_jobs_limit=100,
        )

        stored = top_lists.find_one({"identity_id": str(identity_id)})
        self.assertIsNotNone(stored)
        self.assertEqual(stored["job_ids"], [str(job_id)])

    def test_remove_job_from_top_lists_and_all_user_databases(self):
        job_id = str(ObjectId())
        top_lists = FakeCollection(
            docs=[
                {"identity_id": "id-1", "job_ids": [job_id, "other"], "version": 3},
                {"identity_id": "id-2", "job_ids": ["other"], "version": 1},
            ]
        )
        remove_job_from_top_lists(top_lists, job_id)
        self.assertEqual(
            top_lists.find_one({"identity_id": "id-1"})["job_ids"],
            ["other"],
        )
        self.assertEqual(top_lists.find_one({"identity_id": "id-1"})["version"], 4)

        class FakeClient:
            def __init__(self):
                self.dbs = {
                    "cover_letter_user1": {"top-job-lists": FakeCollection(docs=[{"identity_id": "a", "job_ids": [job_id]}])},
                    "cover_letter_user2": {"top-job-lists": FakeCollection(docs=[{"identity_id": "b", "job_ids": [job_id]}])},
                    "cover_letter_global": {},
                    "admin": {},
                }

            def list_database_names(self):
                return list(self.dbs.keys())

            def __getitem__(self, name):
                return self.dbs[name]

        client = FakeClient()
        remove_job_from_all_user_top_lists(client, job_id)
        self.assertEqual(client.dbs["cover_letter_user1"]["top-job-lists"].docs[0]["job_ids"], [])
        self.assertEqual(client.dbs["cover_letter_user2"]["top-job-lists"].docs[0]["job_ids"], [])

    def test_rebuild_all_top_job_lists_is_idempotent(self):
        identity_id = str(ObjectId())
        job_id = ObjectId()
        global_jobs = FakeCollection(docs=[_job_doc(job_id)])
        user_scores = FakeCollection(docs=[_score_doc(job_id, identity_id, 4.0)])
        user_top = FakeCollection(
            docs=[
                {"identity_id": "stale", "job_ids": ["old"], "version": 1},
            ]
        )

        class FakeClient:
            def __init__(self):
                self.dbs = {
                    "cover_letter_global": {"job-descriptions": global_jobs},
                    "cover_letter_user": {"job-preference-scores": user_scores, "top-job-lists": user_top},
                }

            def list_database_names(self):
                return list(self.dbs.keys())

            def __getitem__(self, name):
                return self.dbs[name]

        client = FakeClient()
        first = rebuild_all_top_job_lists(client, limit=100)
        self.assertEqual(first, {"databases": 1, "identities": 1, "lists": 1})
        self.assertEqual(user_top.find_one({"identity_id": identity_id})["job_ids"], [str(job_id)])
        self.assertIsNone(user_top.find_one({"identity_id": "stale"}))
        self.assertEqual(len(user_top.indexes), 1)

        second = rebuild_all_top_job_lists(client, limit=100)
        self.assertEqual(second, {"databases": 1, "identities": 1, "lists": 1})
        self.assertEqual(user_top.find_one({"identity_id": identity_id})["job_ids"], [str(job_id)])


if __name__ == "__main__":
    unittest.main()
