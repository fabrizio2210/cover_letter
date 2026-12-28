from __future__ import annotations

import unittest
from types import SimpleNamespace

from bson import ObjectId

from src.python.ai_scorer.ai_scorer import (
    ScoringRunManager,
    process_scoring_job,
)
from src.python.ai_scorer.top_jobs import (
    DEFAULT_TOP_JOBS_LIMIT,
    apply_scoring_to_top_job_list,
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
    def _get_value(doc, key):
        if "." not in key:
            return doc.get(key)
        current = doc
        for part in key.split("."):
            if isinstance(current, list):
                return [
                    item.get(part)
                    for item in current
                    if isinstance(item, dict) and part in item
                ]
            if not isinstance(current, dict):
                return None
            current = current.get(part)
        return current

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
            current = FakeCollection._get_value(doc, key)
            if isinstance(value, dict):
                if "$in" in value:
                    if isinstance(current, list):
                        if not any(item in value["$in"] for item in current):
                            return False
                    elif current not in value["$in"]:
                        return False
                    continue
                if "$nin" in value:
                    if current in value["$nin"]:
                        return False
                    continue
                if "$exists" in value:
                    exists = key in doc
                    if bool(value["$exists"]) != exists:
                        return False
                    continue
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
        for key, value in update_doc.get("$unset", {}).items():
            existing.pop(key, None)
        for key, value in update_doc.get("$inc", {}).items():
            existing[key] = int(existing.get(key) or 0) + value
        return None

    @staticmethod
    def _pull_value(items, pull_value):
        if isinstance(pull_value, dict):
            filter_key, filter_value = next(iter(pull_value.items()))
            return [
                item
                for item in items
                if not (isinstance(item, dict) and item.get(filter_key) == filter_value)
            ]
        return [item for item in items if item != pull_value]

    def update_many(self, filter_doc, update_doc):
        for doc in self.docs:
            if not self._matches(doc, filter_doc):
                continue
            for key, value in update_doc.get("$set", {}).items():
                doc[key] = value
            for key, value in update_doc.get("$unset", {}).items():
                doc.pop(key, None)
            for key, value in update_doc.get("$inc", {}).items():
                doc[key] = int(doc.get(key) or 0) + value
            for key, pull_value in update_doc.get("$pull", {}).items():
                doc[key] = self._pull_value(doc.get(key) or [], pull_value)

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


def _job_doc(job_id, *, updated_seconds=100, is_open=True, company=None, title="Engineer"):
    doc = {
        "_id": job_id,
        "title": title,
        "description": f"Description for {title}",
        "location": "Remote",
        "platform": "lever",
        "updated_at": {"seconds": updated_seconds, "nanos": 0},
    }
    if company is not None:
        doc["company"] = company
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

    def _base_rebuild_collections(self, identity_id):
        company_id = ObjectId()
        job_open = ObjectId()
        job_closed = ObjectId()
        job_skipped = ObjectId()
        job_unavailable = ObjectId()
        job_missing = ObjectId()

        companies = FakeCollection(
            docs=[{"_id": company_id, "name": "Acme", "description": "We build things"}]
        )
        jobs = FakeCollection(
            docs=[
                _job_doc(job_open, is_open=True, company=company_id, title="Open"),
                _job_doc(job_closed, is_open=False, company=company_id),
                _job_doc(job_skipped, company=company_id),
                _job_doc(job_unavailable, company=company_id),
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
        return companies, jobs, scores, top_lists, job_open

    def test_rebuild_top_job_list_stores_entries_snapshot_and_increments_version(self):
        identity_id = str(ObjectId())
        companies, jobs, scores, top_lists, job_open = self._base_rebuild_collections(identity_id)

        job_ids = rebuild_top_job_list(
            top_lists,
            jobs,
            scores,
            identity_id,
            limit=100,
            companies_col=companies,
        )
        self.assertEqual(job_ids, [str(job_open)])
        stored = top_lists.find_one({"identity_id": identity_id})
        self.assertEqual(stored["version"], 1)
        self.assertEqual(stored["schema_version"], 2)
        self.assertNotIn("job_ids", stored)
        self.assertEqual(len(stored["entries"]), 1)
        entry = stored["entries"][0]
        self.assertEqual(entry["job_id"], str(job_open))
        self.assertEqual(entry["score"]["weighted_score"], 4.5)
        self.assertEqual(entry["score"]["preference_scores"][0]["score"], 4)
        self.assertEqual(entry["job"]["title"], "Open")
        self.assertEqual(entry["job"]["company_info"]["name"], "Acme")

        # Adding a higher-scored open job replaces the order and bumps version.
        job_new = ObjectId()
        jobs.docs.append(_job_doc(job_new, company=jobs.docs[0]["company"], title="New"))
        scores.docs.append(_score_doc(job_new, identity_id, 5.0))
        job_ids = rebuild_top_job_list(
            top_lists,
            jobs,
            scores,
            identity_id,
            limit=1,
            companies_col=companies,
        )
        self.assertEqual(job_ids, [str(job_new)])
        stored = top_lists.find_one({"identity_id": identity_id})
        self.assertEqual(stored["version"], 2)
        self.assertEqual(stored["entries"][0]["job"]["title"], "New")

    def test_apply_scoring_incrementally_inserts_and_updates_single_entry(self):
        identity_id = str(ObjectId())
        company_id = ObjectId()
        job_a = ObjectId()
        job_b = ObjectId()
        company = {"_id": company_id, "name": "Acme", "description": "desc"}
        companies = FakeCollection(docs=[company])
        jobs = FakeCollection(
            docs=[
                _job_doc(job_a, company=company_id, title="A"),
                _job_doc(job_b, company=company_id, title="B"),
            ]
        )
        scores = FakeCollection(docs=[_score_doc(job_a, identity_id, 4.0)])
        top_lists = FakeCollection()

        job_ids = apply_scoring_to_top_job_list(
            top_lists, jobs, companies, scores, identity_id, str(job_a), limit=2
        )
        self.assertEqual(job_ids, [str(job_a)])
        version_after_first = top_lists.find_one({"identity_id": identity_id})["version"]

        # A stale snapshot title on A must survive a non-full update of B.
        jobs.docs[0]["title"] = "A mutated later"
        scores.docs.append(_score_doc(job_b, identity_id, 5.0))
        job_ids = apply_scoring_to_top_job_list(
            top_lists, jobs, companies, scores, identity_id, str(job_b), limit=2
        )
        self.assertEqual(job_ids, [str(job_b), str(job_a)])
        stored = top_lists.find_one({"identity_id": identity_id})
        self.assertEqual(stored["version"], version_after_first + 1)
        self.assertEqual(stored["entries"][1]["job"]["title"], "A")
        self.assertEqual(stored["entries"][0]["job"]["title"], "B")

        # Re-scoring A lowers it below B and reorders it in place.
        scores.docs[0]["weighted_score"] = 3.0
        job_ids = apply_scoring_to_top_job_list(
            top_lists, jobs, companies, scores, identity_id, str(job_a), limit=2
        )
        self.assertEqual(job_ids, [str(job_b), str(job_a)])
        self.assertEqual(top_lists.find_one({"identity_id": identity_id})["entries"][1]["score"]["weighted_score"], 3.0)

    def test_apply_scoring_skips_write_when_job_stays_outside_limit(self):
        identity_id = str(ObjectId())
        job_a = ObjectId()
        job_b = ObjectId()
        companies = FakeCollection()
        jobs = FakeCollection(docs=[_job_doc(job_a), _job_doc(job_b)])
        scores = FakeCollection(docs=[_score_doc(job_a, identity_id, 5.0)])
        top_lists = FakeCollection()
        apply_scoring_to_top_job_list(top_lists, jobs, companies, scores, identity_id, str(job_a), limit=1)
        before = dict(top_lists.find_one({"identity_id": identity_id}))

        scores.docs.append(_score_doc(job_b, identity_id, 4.0))
        job_ids = apply_scoring_to_top_job_list(
            top_lists, jobs, companies, scores, identity_id, str(job_b), limit=1
        )
        self.assertEqual(job_ids, [str(job_a)])
        after = top_lists.find_one({"identity_id": identity_id})
        self.assertEqual(after["version"], before["version"])
        self.assertEqual([entry["job_id"] for entry in after["entries"]], [str(job_a)])

    def test_apply_scoring_removes_ineligible_job_without_promoting(self):
        identity_id = str(ObjectId())
        job_a = ObjectId()
        job_b = ObjectId()
        companies = FakeCollection()
        jobs = FakeCollection(docs=[_job_doc(job_a), _job_doc(job_b)])
        scores = FakeCollection(
            docs=[_score_doc(job_a, identity_id, 5.0), _score_doc(job_b, identity_id, 4.0)]
        )
        top_lists = FakeCollection()
        rebuild_top_job_list(
            top_lists, jobs, scores, identity_id, limit=1, companies_col=companies
        )
        self.assertEqual(
            [entry["job_id"] for entry in top_lists.find_one({"identity_id": identity_id})["entries"]],
            [str(job_a)],
        )

        # Deem A ineligible through status; list shrinks and does not promote B.
        scores.docs[0]["scoring_status"] = "skipped"
        job_ids = apply_scoring_to_top_job_list(
            top_lists, jobs, companies, scores, identity_id, str(job_a), limit=1
        )
        self.assertEqual(job_ids, [])
        self.assertEqual(top_lists.find_one({"identity_id": identity_id})["entries"], [])

    def test_apply_scoring_builds_from_scratch_when_list_missing_or_empty(self):
        identity_id = str(ObjectId())
        job_a = ObjectId()
        job_b = ObjectId()
        companies = FakeCollection()
        jobs = FakeCollection(docs=[_job_doc(job_a), _job_doc(job_b)])
        scores = FakeCollection(
            docs=[_score_doc(job_a, identity_id, 4.0), _score_doc(job_b, identity_id, 5.0)]
        )
        top_lists = FakeCollection()

        job_ids = apply_scoring_to_top_job_list(
            top_lists, jobs, companies, scores, identity_id, str(job_a), limit=10
        )
        self.assertEqual(job_ids, [str(job_b), str(job_a)])

        # An existing empty list is rebuilt from scratch on incoming eligible score.
        top_lists.docs = [{"identity_id": identity_id, "entries": [], "version": 7}]
        job_ids = apply_scoring_to_top_job_list(
            top_lists, jobs, companies, scores, identity_id, str(job_b), limit=10
        )
        self.assertEqual(job_ids, [str(job_b), str(job_a)])
        self.assertEqual(top_lists.find_one({"identity_id": identity_id})["version"], 8)

    def test_apply_scoring_retries_cas_conflict_and_keeps_competing_entry(self):
        identity_id = str(ObjectId())
        job_a = ObjectId()
        job_b = ObjectId()
        companies = FakeCollection()
        jobs = FakeCollection(docs=[_job_doc(job_a), _job_doc(job_b)])
        scores = FakeCollection(
            docs=[_score_doc(job_a, identity_id, 5.0), _score_doc(job_b, identity_id, 4.0)]
        )

        class ConflictOnceCollection(FakeCollection):
            def __init__(self):
                super().__init__()
                self.remaining_conflicts = 1

            def update_one(self, filter_doc, update_doc, upsert=False):
                if self.remaining_conflicts > 0 and self.docs:
                    self.remaining_conflicts -= 1
                    doc = self.find_one(filter_doc)
                    if doc is not None:
                        doc["version"] = int(doc.get("version") or 0) + 1
                        doc.setdefault("entries", []).append(
                            {
                                "job_id": str(job_b),
                                "score": {"weighted_score": 4.0, "preference_scores": []},
                                "job": {"id": str(job_b), "updated_at": {"seconds": 100}},
                            }
                        )
                    return SimpleNamespace(matched_count=0, modified_count=0, upserted_id=None)
                return super().update_one(filter_doc, update_doc, upsert=upsert)

        top_lists = ConflictOnceCollection()
        rebuild_top_job_list(
            top_lists, jobs, scores, identity_id, limit=10, companies_col=companies
        )
        # Simulate a concurrent writer adding B right before A's incremental update conflicts.
        top_lists.docs[0]["entries"] = [
            entry for entry in top_lists.docs[0]["entries"] if entry.get("job_id") != str(job_b)
        ]
        job_ids = apply_scoring_to_top_job_list(
            top_lists, jobs, companies, scores, identity_id, str(job_a), limit=10
        )
        self.assertEqual(job_ids, [str(job_a), str(job_b)])
        self.assertEqual(top_lists.remaining_conflicts, 0)

    def test_process_scoring_job_populates_materialized_top_list_snapshot(self):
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
                    "updated_at": {"seconds": 100, "nanos": 0},
                }
            ]
        )
        companies = FakeCollection(
            docs=[{"_id": company_id, "name": "Acme", "description": "Platform company"}]
        )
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
        self.assertEqual(len(stored["entries"]), 1)
        entry = stored["entries"][0]
        self.assertEqual(entry["job_id"], str(job_id))
        self.assertEqual(entry["score"]["weighted_score"], 5.0)
        self.assertEqual(entry["score"]["identity_id"], str(identity_id))
        self.assertEqual(entry["job"]["title"], "Platform Engineer")
        self.assertEqual(entry["job"]["company_info"]["name"], "Acme")

    def test_remove_job_from_top_lists_and_all_user_databases(self):
        job_id = str(ObjectId())
        other_job_id = str(ObjectId())
        top_lists = FakeCollection(
            docs=[
                {
                    "identity_id": "id-1",
                    "entries": [
                        {"job_id": job_id, "score": {}, "job": {}},
                        {"job_id": other_job_id, "score": {}, "job": {}},
                    ],
                    "job_ids": [job_id, other_job_id],
                    "version": 3,
                },
                {"identity_id": "id-2", "entries": [{"job_id": other_job_id}], "version": 1},
            ]
        )
        remove_job_from_top_lists(top_lists, job_id)
        first = top_lists.find_one({"identity_id": "id-1"})
        self.assertEqual([entry["job_id"] for entry in first["entries"]], [other_job_id])
        self.assertEqual(first["version"], 4)

        class FakeClient:
            def __init__(self):
                self.dbs = {
                    "cover_letter_user1": {"top-job-lists": FakeCollection(docs=[{"identity_id": "a", "entries": [{"job_id": job_id}], "version": 0}])},
                    "cover_letter_user2": {"top-job-lists": FakeCollection(docs=[{"identity_id": "b", "entries": [{"job_id": job_id}], "version": 0}])},
                    "cover_letter_global": {},
                    "admin": {},
                }

            def list_database_names(self):
                return list(self.dbs.keys())

            def __getitem__(self, name):
                return self.dbs[name]

        client = FakeClient()
        remove_job_from_all_user_top_lists(client, job_id)
        self.assertEqual(client.dbs["cover_letter_user1"]["top-job-lists"].docs[0]["entries"], [])
        self.assertEqual(client.dbs["cover_letter_user2"]["top-job-lists"].docs[0]["entries"], [])

    def test_rebuild_all_top_job_lists_is_idempotent(self):
        identity_id = str(ObjectId())
        job_id = ObjectId()
        global_jobs = FakeCollection(docs=[_job_doc(job_id)])
        global_companies = FakeCollection()
        user_scores = FakeCollection(docs=[_score_doc(job_id, identity_id, 4.0)])
        user_top = FakeCollection(
            docs=[
                {"identity_id": "stale", "entries": [], "version": 1},
            ]
        )

        class FakeClient:
            def __init__(self):
                self.dbs = {
                    "cover_letter_global": {
                        "job-descriptions": global_jobs,
                        "companies": global_companies,
                    },
                    "cover_letter_user": {"job-preference-scores": user_scores, "top-job-lists": user_top},
                }

            def list_database_names(self):
                return list(self.dbs.keys())

            def __getitem__(self, name):
                return self.dbs[name]

        client = FakeClient()
        first = rebuild_all_top_job_lists(client, limit=100)
        self.assertEqual(first, {"databases": 1, "identities": 1, "lists": 1})
        stored = user_top.find_one({"identity_id": identity_id})
        self.assertEqual([entry["job_id"] for entry in stored["entries"]], [str(job_id)])
        self.assertIsNone(user_top.find_one({"identity_id": "stale"}))
        self.assertEqual(len(user_top.indexes), 1)

        second = rebuild_all_top_job_lists(client, limit=100)
        self.assertEqual(second, {"databases": 1, "identities": 1, "lists": 1})
        self.assertEqual(
            [entry["job_id"] for entry in user_top.find_one({"identity_id": identity_id})["entries"]],
            [str(job_id)],
        )


if __name__ == "__main__":
    unittest.main()
