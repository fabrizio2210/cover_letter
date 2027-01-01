from __future__ import annotations

import json
import os
import unittest
from unittest.mock import patch

import httpx
from bson import ObjectId

from src.python.ai_scorer import ai_scorer as ai_scorer_module
from src.python.common import common_pb2
from src.python.ai_scorer.ai_scorer import (
    ScoringRunManager,
    build_decision_provider,
    build_mongo_client,
    build_preference_score_doc,
    build_redis_client,
    compute_and_persist_aggregate,
    dequeue_scoring_message,
    estimate_identity_scoring_backlog,
    normalize_description_markdown,
    now_timestamp_dict,
    parse_object_id,
    parse_worker_pool_size,
    process_scoring_job,
    resolve_max_description_chars,
    resolve_max_guidance_chars,
    resolve_max_preferences,
    resolve_max_retries,
    resolve_na_threshold,
    resolve_scoring_context,
    resolve_timeout_seconds,
    score_preferences_batch,
    stable_test_score,
)
from src.python.ai_scorer.decision_api.parsing import parse_decisions_response
from src.python.ai_scorer.decision_api.types import JobBatch, PreferenceCase
from src.python.ai_scorer.decision_api.prompts import build_decisions_request
from src.python.ai_scorer.gemini_budget import GeminiBudgetExceeded
from src.python.ai_scorer.decision_api.providers import (
    GeminiDecisionsProvider,
    MissingCredentialsError,
    ProviderError,
    ProviderHTTPError,
    ProviderResponse,
)


class FakeCollection:
    def __init__(self, docs=None):
        self.docs = docs or []

    @staticmethod
    def _matches(doc, filter_doc):
        if "$or" in filter_doc:
            branches = filter_doc.get("$or", [])
            if not any(FakeCollection._matches(doc, branch) for branch in branches):
                return False

        for key, value in filter_doc.items():
            if key == "$or":
                continue
            if isinstance(value, dict) and "$in" in value:
                if doc.get(key) not in value["$in"]:
                    return False
                continue
            if doc.get(key) != value:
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

    def update_one(self, filter_doc, update_doc, upsert=False):
        existing = self.find_one(filter_doc)
        if existing is None:
            if not upsert:
                return
            existing = dict(filter_doc)
            self.docs.append(existing)

        for key, value in update_doc.get("$set", {}).items():
            existing[key] = value

    def count_documents(self, filter_doc):
        return len(self.find(filter_doc))


class FakeRedisClient:
    def __init__(self):
        self.published_messages = []

    def publish(self, channel, payload):
        self.published_messages.append((channel, payload))


class FakeDecisionsProvider:
    def __init__(self, *, noul=0.9, score=4, noul_by_guidance=None, score_by_guidance=None):
        self.calls = []
        self.noul = noul
        self.score = score
        self.noul_by_guidance = noul_by_guidance or {}
        self.score_by_guidance = score_by_guidance or {}

    def score_batch(self, batch):
        self.calls.append(batch)
        body, question_map = build_decisions_request(batch, "gemini-decision-2")
        answers = {}
        for question_key, question in body["questions"].items():
            instructions = question["instructions"]
            if question["type"] == "noul":
                probability = self.noul
                for marker, value in self.noul_by_guidance.items():
                    if marker in instructions:
                        probability = value
                        break
                answers[question_key] = {
                    "noul": probability,
                    "confidence": probability,
                    "type": "noul",
                }
            else:
                score = self.score
                for marker, value in self.score_by_guidance.items():
                    if marker in instructions:
                        score = value
                        break
                probabilities = {str(index): 0.0 for index in range(6)}
                probabilities[str(score)] = 1.0
                answers[question_key] = {
                    "score": float(score),
                    "probabilities": probabilities,
                    "type": "score",
                }
        return ProviderResponse(
            payload={"answers": answers},
            raw_text="",
            request_body=body,
            question_map=question_map,
        )


class FailingProvider:
    def __init__(self, error):
        self.error = error
        self.calls = []

    def score_batch(self, batch):
        self.calls.append(batch)
        raise self.error


class AiScorerUnitTests(unittest.TestCase):
    def test_normalize_description_markdown_converts_common_tags(self):
        html_description = (
            "<h2>Role</h2><p>Build <strong>systems</strong> for users.</p>"
            "<ul><li>Python</li><li>Go</li></ul>"
            '<p>Apply at <a href="https://example.com/jobs/1">this link</a>.</p>'
        )

        normalized = normalize_description_markdown(html_description)

        self.assertIn("## Role", normalized)
        self.assertIn("**systems**", normalized)
        self.assertIn("- Python", normalized)
        self.assertIn("- Go", normalized)
        self.assertIn("[this link](https://example.com/jobs/1)", normalized)
        self.assertNotIn("<p>", normalized)

    def test_parse_object_id_handles_valid_and_invalid_values(self):
        oid = ObjectId()
        self.assertEqual(parse_object_id(oid), oid)
        self.assertEqual(parse_object_id(str(oid)), oid)
        self.assertIsNone(parse_object_id("not-an-object-id"))

    def test_stable_test_score_is_deterministic_and_in_range(self):
        score_a = stable_test_score("job-1", "remote")
        score_b = stable_test_score("job-1", "remote")
        self.assertEqual(score_a, score_b)
        self.assertGreaterEqual(score_a, 0)
        self.assertLessEqual(score_a, 5)

    def test_resolve_scoring_context_requires_identity_id_even_with_field_metadata(self):
        field_id = ObjectId()
        company_id = ObjectId()
        job_id = ObjectId()
        identity_id = ObjectId()

        jobs = FakeCollection(
            docs=[
                {
                    "_id": job_id,
                    "company": company_id,
                    "title": "Platform Engineer",
                    "description": "Work on infra",
                }
            ]
        )
        companies = FakeCollection(docs=[{"_id": company_id, "field": field_id, "name": "Acme"}])
        identities = FakeCollection(
            docs=[
                {
                    "_id": identity_id,
                    "field": field_id,
                    "name": "Fab",
                    "preferences": [
                        {"key": "remote", "guidance": "Remote", "weight": 2, "enabled": True},
                    ],
                }
            ]
        )

        context, error = resolve_scoring_context(jobs, companies, identities, str(job_id))

        self.assertEqual(error, "identity_not_found")
        _, _, identity_doc, enabled = context
        self.assertIsNone(identity_doc)
        self.assertIsNone(enabled)

    def test_resolve_scoring_context_with_identity_id_resolves_identity(self):
        company_id = ObjectId()
        job_id = ObjectId()
        identity_id = ObjectId()

        jobs = FakeCollection(
            docs=[{"_id": job_id, "company": company_id, "title": "SRE", "description": "Ops"}]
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

        context, error = resolve_scoring_context(
            jobs, companies, identities, str(job_id), identity_id=str(identity_id)
        )

        self.assertIsNone(error)
        self.assertIsNotNone(context)
        _, _, identity_doc, enabled = context
        self.assertIsNotNone(identity_doc)
        self.assertEqual(len(enabled), 1)

    def test_resolve_scoring_context_invalid_identity_id_fails_without_fallback(self):
        company_id = ObjectId()
        job_id = ObjectId()
        real_identity_id = ObjectId()
        wrong_identity_id = ObjectId()

        jobs = FakeCollection(docs=[{"_id": job_id, "company": company_id}])
        companies = FakeCollection(docs=[{"_id": company_id}])
        identities = FakeCollection(
            docs=[
                {
                    "_id": real_identity_id,
                    "preferences": [{"key": "remote", "guidance": "Remote", "weight": 1, "enabled": True}],
                }
            ]
        )

        _, error = resolve_scoring_context(
            jobs, companies, identities, str(job_id), identity_id=str(wrong_identity_id)
        )

        self.assertEqual(error, "identity_not_found")

    def test_score_preferences_batch_builds_one_request_without_preference_key(self):
        provider = FakeDecisionsProvider()
        preferences = [
            {"key": "secret_backend_key", "guidance": "Prefers backend work", "weight": 1, "enabled": True},
            {"key": "secret_remote_key", "guidance": "Prefers remote work", "weight": 1, "enabled": True},
        ]

        results = score_preferences_batch(
            provider,
            {
                "title": "Backend Engineer",
                "location": "Remote",
                "description": "<p>Build <strong>APIs</strong></p>",
                "platform": "lever",
                "company": "Acme",
            },
            preferences,
            job_id="job-1",
            test_mode=False,
        )

        self.assertEqual(len(provider.calls), 1)
        self.assertEqual(len(results), 2)
        self.assertTrue(all(result["score_available"] for result in results))
        self.assertEqual([result["score"] for result in results], [4, 4])

        batch = provider.calls[0]
        body, _ = build_decisions_request(batch, "gemini-decision-2")
        self.assertEqual(body["model"], "gemini-decision-2")
        self.assertIn("Title: Backend Engineer", body["input"])
        self.assertIn("Location: Remote", body["input"])
        self.assertIn("**APIs**", body["input"])
        self.assertEqual(len(body["questions"]), 4)
        self.assertEqual(
            set(body["questions"]),
            {"p0__noul", "p0__score", "p1__noul", "p1__score"},
        )
        serialized = json.dumps(body)
        self.assertNotIn("preference_key", serialized)
        self.assertNotIn("secret_backend_key", serialized)
        self.assertNotIn("secret_remote_key", serialized)
        self.assertIn("Prefers backend work", serialized)
        self.assertIn("Prefers remote work", serialized)
        self.assertNotIn("lever", serialized)
        self.assertNotIn("Acme", serialized)

    def test_score_preferences_batch_chunks_over_api_limit(self):
        provider = FakeDecisionsProvider()
        preferences = [
            {"key": f"pref-{index}", "guidance": f"Guidance {index}", "weight": 1, "enabled": True}
            for index in range(501)
        ]

        results = score_preferences_batch(
            provider,
            {"title": "Engineer", "location": "Remote", "description": "Desc"},
            preferences,
            job_id="job-1",
            test_mode=False,
        )

        self.assertEqual(len(results), 501)
        self.assertEqual(len(provider.calls), 2)
        self.assertEqual([len(call.preferences) for call in provider.calls], [500, 1])

    def test_score_preferences_batch_applies_na_threshold_and_description_cap(self):
        provider = FakeDecisionsProvider(
            noul_by_guidance={"Needs evidence": 0.2},
            score_by_guidance={"Needs evidence": 5},
        )
        preferences = [
            {"key": "na", "guidance": "Needs evidence", "weight": 1, "enabled": True},
        ]

        results = score_preferences_batch(
            provider,
            {"title": "Engineer", "location": "Remote", "description": "abcdefghij"},
            preferences,
            job_id="job-1",
            test_mode=False,
            na_threshold=0.5,
            max_description_chars=5,
        )

        self.assertEqual(results, [{"score": 0, "score_available": False}])
        body, _ = build_decisions_request(provider.calls[0], "gemini-decision-2")
        self.assertIn("Description:\nabcde", body["input"])
        self.assertNotIn("abcdefghij", body["input"])

    def test_score_preferences_batch_test_mode_has_no_provider_calls(self):
        results = score_preferences_batch(
            None,
            {},
            [{"key": "remote", "guidance": "Remote"}],
            job_id="job-1",
            test_mode=True,
        )

        self.assertEqual(
            results,
            [{"score": stable_test_score("job-1", "remote"), "score_available": True}],
        )

    def test_shared_parser_reconstructs_joint_distribution(self):
        question_map = {
            "p0__noul": {"case_id": "c", "preference_key": "remote", "type": "noul"},
            "p0__score": {"case_id": "c", "preference_key": "remote", "type": "score"},
        }
        payload = {
            "answers": {
                "p0__noul": {"noul": 0.8, "type": "noul"},
                "p0__score": {
                    "probabilities": {"0": 0.0, "1": 0.0, "2": 0.0, "3": 0.0, "4": 1.0, "5": 0.0},
                    "type": "score",
                },
            }
        }

        prediction = parse_decisions_response(payload, question_map, na_threshold=0.5)["c"]

        self.assertTrue(prediction.valid)
        self.assertEqual(prediction.score, 4)
        self.assertAlmostEqual(prediction.distribution["na"], 0.2)
        self.assertAlmostEqual(prediction.distribution["4"], 0.8)

    def test_compute_and_persist_aggregate_updates_score_document(self):
        job_id = ObjectId()
        identity_id = ObjectId()

        scores = FakeCollection(
            docs=[
                {
                    "job_id": str(job_id),
                    "identity_id": str(identity_id),
                    "preference_scores": [
                        {
                            "preference_key": "remote",
                            "preference_weight": 2.0,
                            "score": 5,
                            "score_available": True,
                        },
                        {
                            "preference_key": "coding",
                            "preference_weight": 1.0,
                            "score": 3,
                            "score_available": True,
                        },
                    ],
                },
            ]
        )

        compute_and_persist_aggregate(scores, {"_id": job_id}, {"_id": identity_id})

        updated = scores.find_one({"job_id": str(job_id), "identity_id": str(identity_id)})
        self.assertEqual(updated.get("scoring_status"), "scored")
        self.assertTrue(updated.get("weighted_score_available"))
        self.assertAlmostEqual(updated.get("weighted_score"), (5 * 2.0 + 3 * 1.0) / (2.0 + 1.0))

    def test_compute_and_persist_aggregate_skips_unavailable_scores(self):
        job_id = ObjectId()
        identity_id = ObjectId()
        scores = FakeCollection(
            docs=[
                {
                    "job_id": str(job_id),
                    "identity_id": str(identity_id),
                    "preference_scores": [
                        {"preference_key": "remote", "preference_weight": 2.0, "score": 5, "score_available": True},
                        {"preference_key": "culture", "preference_weight": 10.0, "score": 0, "score_available": False},
                    ],
                },
            ]
        )

        compute_and_persist_aggregate(scores, {"_id": job_id}, {"_id": identity_id})

        updated = scores.find_one({"job_id": str(job_id), "identity_id": str(identity_id)})
        self.assertTrue(updated.get("weighted_score_available"))
        self.assertEqual(updated.get("weighted_score"), 5.0)

    def test_compute_and_persist_aggregate_all_scores_unavailable(self):
        job_id = ObjectId()
        identity_id = ObjectId()
        scores = FakeCollection(
            docs=[
                {
                    "job_id": str(job_id),
                    "identity_id": str(identity_id),
                    "preference_scores": [
                        {"preference_key": "remote", "preference_weight": 2.0, "score": 0, "score_available": False},
                    ],
                },
            ]
        )

        compute_and_persist_aggregate(scores, {"_id": job_id}, {"_id": identity_id})

        updated = scores.find_one({"job_id": str(job_id), "identity_id": str(identity_id)})
        self.assertFalse(updated.get("weighted_score_available"))
        self.assertEqual(updated.get("weighted_score"), 0.0)

    def _scoring_fixture(self, *, identity_preferences=None, score_docs=None, job_doc=None):
        company_id = ObjectId()
        job_id = ObjectId()
        identity_id = ObjectId()
        job_doc = job_doc or {
            "_id": job_id,
            "company": company_id,
            "title": "Platform Engineer",
            "description": "distributed systems",
            "location": "Remote",
            "platform": "lever",
        }
        preferences = identity_preferences if identity_preferences is not None else [
            {"key": "remote", "guidance": "Remote", "weight": 2, "enabled": True},
            {"key": "backend", "guidance": "Backend", "weight": 1, "enabled": True},
        ]
        jobs = FakeCollection(docs=[job_doc])
        companies = FakeCollection(docs=[{"_id": company_id, "name": "Acme"}])
        identities = FakeCollection(
            docs=[{"_id": identity_id, "name": "Fab", "preferences": preferences}]
        )
        score_docs = FakeCollection(docs=score_docs or [])
        scoring_run_manager = ScoringRunManager(jobs, score_docs)
        return jobs, companies, identities, score_docs, scoring_run_manager, job_id, identity_id

    def test_process_scoring_job_batches_and_persists_scores(self):
        jobs, companies, identities, score_docs, manager, job_id, identity_id = self._scoring_fixture()
        provider = FakeDecisionsProvider(
            score_by_guidance={"Remote": 4, "Backend": 5},
        )

        process_scoring_job(
            job_id=str(job_id),
            job_descriptions_col=jobs,
            companies_col=companies,
            identities_col=identities,
            job_preference_scores_col=score_docs,
            redis_client=FakeRedisClient(),
            scoring_progress_channel="scoring_progress_channel",
            scoring_run_manager=manager,
            decision_provider=provider,
            test_mode=False,
            identity_id=str(identity_id),
        )

        self.assertEqual(len(provider.calls), 1)
        stored = score_docs.find_one({"job_id": str(job_id), "identity_id": str(identity_id)})
        self.assertEqual(stored.get("scoring_status"), "scored")
        pref_scores = stored.get("preference_scores")
        self.assertEqual(len(pref_scores), 2)
        self.assertEqual([entry["score"] for entry in pref_scores], [4, 5])
        self.assertAlmostEqual(stored.get("weighted_score"), (4 * 2 + 5 * 1) / 3)
        for entry in pref_scores:
            self.assertIn("scored_at", entry)
            self.assertTrue(entry["score_available"])

    def test_process_scoring_job_enforces_preference_guidance_and_description_caps(self):
        preferences = [
            {"key": f"pref{i}", "guidance": f"guidance-{i}-very-long", "weight": 1, "enabled": True}
            for i in range(25)
        ]
        jobs, companies, identities, score_docs, manager, job_id, identity_id = self._scoring_fixture(
            identity_preferences=preferences,
            job_doc={
                "company": None,
                "title": "Engineer",
                "description": "A" * 200,
                "location": "Remote",
            },
        )
        jobs.docs[0]["_id"] = job_id
        jobs.docs[0]["company"] = companies.docs[0]["_id"]
        provider = FakeDecisionsProvider()

        process_scoring_job(
            job_id=str(job_id),
            job_descriptions_col=jobs,
            companies_col=companies,
            identities_col=identities,
            job_preference_scores_col=score_docs,
            redis_client=FakeRedisClient(),
            scoring_progress_channel="scoring_progress_channel",
            scoring_run_manager=manager,
            decision_provider=provider,
            test_mode=False,
            identity_id=str(identity_id),
            max_description_chars=12,
            max_preferences=3,
            max_guidance_chars=8,
        )

        self.assertEqual(len(provider.calls), 1)
        batch = provider.calls[0]
        self.assertEqual(len(batch.preferences), 3)
        self.assertLessEqual(len(batch.description), 12)
        for case in batch.preferences:
            self.assertLessEqual(len(case.preference_guidance), 8)
        stored = score_docs.find_one({"job_id": str(job_id), "identity_id": str(identity_id)})
        self.assertEqual(stored.get("scoring_status"), "scored")
        pref_scores = stored.get("preference_scores")
        self.assertEqual(len(pref_scores), 3)
        for entry in pref_scores:
            self.assertLessEqual(len(entry["preference_guidance"]), 8)

        process_scoring_job(
            job_id=str(job_id),
            job_descriptions_col=jobs,
            companies_col=companies,
            identities_col=identities,
            job_preference_scores_col=score_docs,
            redis_client=FakeRedisClient(),
            scoring_progress_channel="scoring_progress_channel",
            scoring_run_manager=manager,
            decision_provider=provider,
            test_mode=False,
            identity_id=str(identity_id),
            max_description_chars=12,
            max_preferences=3,
            max_guidance_chars=8,
        )
        self.assertEqual(len(provider.calls), 1)

    def test_process_scoring_job_success_path_test_mode_needs_no_provider(self):
        jobs, companies, identities, score_docs, manager, job_id, identity_id = self._scoring_fixture()

        process_scoring_job(
            job_id=str(job_id),
            job_descriptions_col=jobs,
            companies_col=companies,
            identities_col=identities,
            job_preference_scores_col=score_docs,
            redis_client=FakeRedisClient(),
            scoring_progress_channel="scoring_progress_channel",
            scoring_run_manager=manager,
            decision_provider=None,
            test_mode=True,
            identity_id=str(identity_id),
        )

        stored = score_docs.find_one({"job_id": str(job_id), "identity_id": str(identity_id)})
        self.assertEqual(stored.get("scoring_status"), "scored")
        self.assertEqual(len(stored.get("preference_scores")), 2)

    def test_process_scoring_job_sets_skipped_when_no_preferences(self):
        jobs, companies, identities, score_docs, manager, job_id, identity_id = self._scoring_fixture(
            identity_preferences=[],
        )

        process_scoring_job(
            job_id=str(job_id),
            job_descriptions_col=jobs,
            companies_col=companies,
            identities_col=identities,
            job_preference_scores_col=score_docs,
            redis_client=FakeRedisClient(),
            scoring_progress_channel="scoring_progress_channel",
            scoring_run_manager=manager,
            test_mode=True,
            identity_id=str(identity_id),
        )

        stored = score_docs.find_one({"job_id": str(job_id), "identity_id": str(identity_id)})
        self.assertEqual(stored.get("scoring_status"), "skipped")
        self.assertEqual(stored.get("preference_scores"), [])

    def test_process_scoring_job_skips_empty_job_text(self):
        jobs, companies, identities, score_docs, manager, job_id, identity_id = self._scoring_fixture(
            job_doc={
                "_id": None,
                "company": None,
                "title": "",
                "description": "",
                "location": "",
            }
        )
        jobs.docs[0]["_id"] = job_id
        jobs.docs[0]["company"] = companies.docs[0]["_id"]
        provider = FakeDecisionsProvider()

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
        )

        self.assertEqual(provider.calls, [])
        stored = score_docs.find_one({"job_id": str(job_id), "identity_id": str(identity_id)})
        self.assertEqual(stored.get("scoring_status"), "skipped")

    def test_process_scoring_job_skips_closed_job_without_provider_call(self):
        jobs, companies, identities, score_docs, manager, job_id, identity_id = self._scoring_fixture()
        jobs.docs[0]["is_open"] = False
        provider = FakeDecisionsProvider()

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
        )

        self.assertEqual(provider.calls, [])
        stored = score_docs.find_one({"job_id": str(job_id), "identity_id": str(identity_id)})
        self.assertEqual(stored.get("scoring_status"), "skipped")
        self.assertEqual(stored.get("preference_scores"), [])

    def test_process_scoring_job_preserves_existing_scores_for_closed_job(self):
        existing_scores = [
            {
                "preference_key": "remote",
                "preference_guidance": "Remote",
                "preference_weight": 2.0,
                "score": 5,
                "score_available": True,
                "scored_at": {"seconds": 100, "nanos": 0},
            },
        ]
        jobs, companies, identities, score_docs, manager, job_id, identity_id = self._scoring_fixture(
            score_docs=[
                {
                    "job_id": "",
                    "identity_id": "",
                    "scoring_status": "scored",
                    "preference_scores": existing_scores,
                    "weighted_score": 5.0,
                    "weighted_score_available": True,
                },
            ],
        )
        jobs.docs[0]["is_open"] = False
        score_docs.docs[0]["job_id"] = str(job_id)
        score_docs.docs[0]["identity_id"] = str(identity_id)
        provider = FakeDecisionsProvider()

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
        )

        self.assertEqual(provider.calls, [])
        stored = score_docs.find_one({"job_id": str(job_id), "identity_id": str(identity_id)})
        self.assertEqual(stored.get("scoring_status"), "scored")
        self.assertEqual(stored.get("preference_scores"), existing_scores)
        self.assertEqual(stored.get("weighted_score"), 5.0)

    def test_process_scoring_job_marks_empty_queued_closed_job_skipped(self):
        jobs, companies, identities, score_docs, manager, job_id, identity_id = self._scoring_fixture()
        jobs.docs[0]["is_open"] = False
        score_docs.docs.append(
            {
                "job_id": str(job_id),
                "identity_id": str(identity_id),
                "scoring_status": "queued",
                "preference_scores": [],
                "weighted_score_available": False,
            }
        )
        provider = FakeDecisionsProvider()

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
        )

        self.assertEqual(provider.calls, [])
        stored = score_docs.find_one({"job_id": str(job_id), "identity_id": str(identity_id)})
        self.assertEqual(stored.get("scoring_status"), "skipped")

    def test_process_scoring_job_scores_job_when_is_open_missing_or_true(self):
        for is_open in (None, True):
            with self.subTest(is_open=is_open):
                jobs, companies, identities, score_docs, manager, job_id, identity_id = self._scoring_fixture()
                if is_open is not None:
                    jobs.docs[0]["is_open"] = is_open
                provider = FakeDecisionsProvider()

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
                )

                self.assertEqual(len(provider.calls), 1)
                stored = score_docs.find_one({"job_id": str(job_id), "identity_id": str(identity_id)})
                self.assertEqual(stored.get("scoring_status"), "scored")

    def test_estimate_identity_scoring_backlog_excludes_closed_jobs(self):
        jobs, _, identities, score_docs, _, _, _ = self._scoring_fixture()
        identity_doc = identities.docs[0]

        self.assertEqual(
            estimate_identity_scoring_backlog(jobs, score_docs, identity_doc),
            1,
        )

        jobs.docs[0]["is_open"] = False
        self.assertEqual(
            estimate_identity_scoring_backlog(jobs, score_docs, identity_doc),
            0,
        )

    def test_process_scoring_job_records_skipped_for_unknown_identity(self):
        jobs, companies, identities, score_docs, manager, job_id, identity_id = self._scoring_fixture()
        missing_identity_id = str(ObjectId())

        process_scoring_job(
            job_id=str(job_id),
            job_descriptions_col=jobs,
            companies_col=companies,
            identities_col=identities,
            job_preference_scores_col=score_docs,
            redis_client=FakeRedisClient(),
            scoring_progress_channel="ch",
            scoring_run_manager=manager,
            test_mode=True,
            identity_id=missing_identity_id,
        )

        stored = score_docs.find_one({"job_id": str(job_id), "identity_id": missing_identity_id})
        self.assertIsNotNone(stored)
        self.assertEqual(stored.get("scoring_status"), "skipped")

    def test_process_scoring_job_reuses_scores_when_guidance_unchanged(self):
        company_id = ObjectId()
        job_id = ObjectId()
        identity_id = ObjectId()
        jobs = FakeCollection(
            docs=[{ "_id": job_id, "company": company_id, "title": "Eng", "description": "desc", "location": "Remote" }]
        )
        companies = FakeCollection(docs=[{"_id": company_id, "name": "Acme"}])
        identities = FakeCollection(
            docs=[{
                "_id": identity_id, "name": "Fab",
                "preferences": [
                    {"key": "remote", "guidance": "Remote work", "weight": 1, "enabled": True},
                    {"key": "backend", "guidance": "Backend only", "weight": 1, "enabled": True},
                ],
            }]
        )
        score_docs = FakeCollection(
            docs=[{
                "job_id": str(job_id), "identity_id": str(identity_id),
                "preference_scores": [
                    {"preference_key": "remote", "preference_guidance": "Remote work",
                     "preference_weight": 1.0, "score": 5, "score_available": True,
                     "scored_at": {"seconds": 100, "nanos": 0}},
                    {"preference_key": "backend", "preference_guidance": "Backend only",
                     "preference_weight": 1.0, "score": 4, "score_available": True,
                     "scored_at": {"seconds": 200, "nanos": 0}},
                ],
                "scoring_status": "scored",
                "weighted_score": 4.5,
            }]
        )
        provider = FakeDecisionsProvider()
        manager = ScoringRunManager(jobs, score_docs)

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
        )

        self.assertEqual(provider.calls, [])
        stored = score_docs.find_one({"job_id": str(job_id), "identity_id": str(identity_id)})
        pref_map = {p["preference_key"]: p for p in stored.get("preference_scores", [])}
        self.assertEqual(pref_map["remote"]["scored_at"]["seconds"], 100)
        self.assertEqual(pref_map["backend"]["scored_at"]["seconds"], 200)

    def test_process_scoring_job_recomputes_only_changed_guidance(self):
        company_id = ObjectId()
        job_id = ObjectId()
        identity_id = ObjectId()
        jobs = FakeCollection(
            docs=[{ "_id": job_id, "company": company_id, "title": "Eng", "description": "desc", "location": "Remote" }]
        )
        companies = FakeCollection(docs=[{"_id": company_id, "name": "Acme"}])
        identities = FakeCollection(
            docs=[{
                "_id": identity_id, "name": "Fab",
                "preferences": [
                    {"key": "remote", "guidance": "Fully remote", "weight": 1, "enabled": True},
                    {"key": "backend", "guidance": "Backend only", "weight": 1, "enabled": True},
                ],
            }]
        )
        score_docs = FakeCollection(
            docs=[{
                "job_id": str(job_id), "identity_id": str(identity_id),
                "preference_scores": [
                    {"preference_key": "remote", "preference_guidance": "Remote work",
                     "preference_weight": 1.0, "score": 5, "score_available": True,
                     "scored_at": {"seconds": 100, "nanos": 0}},
                    {"preference_key": "backend", "preference_guidance": "Backend only",
                     "preference_weight": 1.0, "score": 4, "score_available": True,
                     "scored_at": {"seconds": 200, "nanos": 0}},
                ],
                "scoring_status": "scored",
                "weighted_score": 4.5,
            }]
        )
        provider = FakeDecisionsProvider()
        manager = ScoringRunManager(jobs, score_docs)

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
        )

        self.assertEqual(len(provider.calls), 1)
        self.assertEqual(len(provider.calls[0].preferences), 1)
        self.assertEqual(provider.calls[0].preferences[0].preference_guidance, "Fully remote")
        stored = score_docs.find_one({"job_id": str(job_id), "identity_id": str(identity_id)})
        pref_map = {p["preference_key"]: p for p in stored.get("preference_scores", [])}
        self.assertEqual(pref_map["remote"]["preference_guidance"], "Fully remote")
        self.assertEqual(pref_map["backend"]["scored_at"]["seconds"], 200)

    def test_process_scoring_job_removes_stale_preference_on_rescore(self):
        company_id = ObjectId()
        job_id = ObjectId()
        identity_id = ObjectId()
        jobs = FakeCollection(
            docs=[{ "_id": job_id, "company": company_id, "title": "Eng", "description": "desc", "location": "Remote" }]
        )
        companies = FakeCollection(docs=[{"_id": company_id, "name": "Acme"}])
        identities = FakeCollection(
            docs=[{
                "_id": identity_id, "name": "Fab",
                "preferences": [
                    {"key": "remote", "guidance": "Remote", "weight": 2, "enabled": True},
                ],
            }]
        )
        score_docs = FakeCollection(
            docs=[{
                "job_id": str(job_id), "identity_id": str(identity_id),
                "preference_scores": [
                    {"preference_key": "remote", "preference_guidance": "Remote",
                     "preference_weight": 2.0, "score": 4, "score_available": True,
                     "scored_at": {"seconds": 100, "nanos": 0}},
                    {"preference_key": "system_design", "preference_guidance": "Good architecture",
                     "preference_weight": 1.0, "score": 3, "score_available": True,
                     "scored_at": {"seconds": 100, "nanos": 0}},
                ],
                "scoring_status": "scored",
                "weighted_score": 3.67,
            }]
        )
        provider = FakeDecisionsProvider()
        manager = ScoringRunManager(jobs, score_docs)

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
        )

        self.assertEqual(provider.calls, [])
        stored = score_docs.find_one({"job_id": str(job_id), "identity_id": str(identity_id)})
        pref_keys = [p["preference_key"] for p in stored.get("preference_scores", [])]
        self.assertEqual(pref_keys, ["remote"])
        self.assertAlmostEqual(stored.get("weighted_score"), 4.0)

    def test_process_scoring_job_recomputes_weighted_score_on_weight_change(self):
        company_id = ObjectId()
        job_id = ObjectId()
        identity_id = ObjectId()
        jobs = FakeCollection(
            docs=[{ "_id": job_id, "company": company_id, "title": "Eng", "description": "desc", "location": "Remote" }]
        )
        companies = FakeCollection(docs=[{"_id": company_id, "name": "Acme"}])
        identities = FakeCollection(
            docs=[{
                "_id": identity_id, "name": "Fab",
                "preferences": [
                    {"key": "remote", "guidance": "Remote", "weight": 3, "enabled": True},
                    {"key": "backend", "guidance": "Backend only", "weight": 1, "enabled": True},
                ],
            }]
        )
        score_docs = FakeCollection(
            docs=[{
                "job_id": str(job_id), "identity_id": str(identity_id),
                "preference_scores": [
                    {"preference_key": "remote", "preference_guidance": "Remote",
                     "preference_weight": 1.0, "score": 5, "score_available": True,
                     "scored_at": {"seconds": 100, "nanos": 0}},
                    {"preference_key": "backend", "preference_guidance": "Backend only",
                     "preference_weight": 1.0, "score": 3, "score_available": True,
                     "scored_at": {"seconds": 200, "nanos": 0}},
                ],
                "scoring_status": "scored",
                "weighted_score": 4.0,
            }]
        )
        provider = FakeDecisionsProvider()
        manager = ScoringRunManager(jobs, score_docs)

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
        )

        self.assertEqual(provider.calls, [])
        stored = score_docs.find_one({"job_id": str(job_id), "identity_id": str(identity_id)})
        self.assertAlmostEqual(stored.get("weighted_score"), 4.5)

    def test_build_preference_score_doc_persists_proto_default_fields(self):
        entry = build_preference_score_doc(
            {
                "key": "few-meetings",
                "guidance": "Low meetings",
                "weight": 3,
            },
            {"score": 0, "score_available": False},
        )

        self.assertEqual(entry["preference_key"], "few-meetings")
        self.assertEqual(entry["preference_guidance"], "Low meetings")
        self.assertEqual(entry["preference_weight"], 3.0)
        self.assertEqual(entry["score"], 0)
        self.assertIs(entry["score_available"], False)
        self.assertIn("seconds", entry["scored_at"])

    def test_process_scoring_job_rescores_legacy_entry_missing_score_fields(self):
        company_id = ObjectId()
        job_id = ObjectId()
        identity_id = ObjectId()
        jobs = FakeCollection(
            docs=[{ "_id": job_id, "company": company_id, "title": "Eng", "description": "desc", "location": "Remote" }]
        )
        companies = FakeCollection(docs=[{"_id": company_id, "name": "Acme"}])
        identities = FakeCollection(
            docs=[{
                "_id": identity_id, "name": "Fab",
                "preferences": [
                    {"key": "remote", "guidance": "Remote", "weight": 2, "enabled": True},
                    {"key": "few-meetings", "guidance": "Low meetings", "weight": 3, "enabled": True},
                ],
            }]
        )
        score_docs = FakeCollection(
            docs=[{
                "job_id": str(job_id), "identity_id": str(identity_id),
                "preference_scores": [
                    {"preference_key": "remote", "preference_guidance": "Remote",
                     "preference_weight": 2.0, "score": 4, "score_available": True,
                     "scored_at": {"seconds": 100, "nanos": 0}},
                    {"preference_key": "few-meetings", "preference_guidance": "Low meetings",
                     "preference_weight": 3.0, "scored_at": {"seconds": 100, "nanos": 0}},
                ],
                "scoring_status": "scored",
                "weighted_score": 1.6,
            }]
        )
        provider = FakeDecisionsProvider(noul_by_guidance={"Low meetings": 0.2})
        manager = ScoringRunManager(jobs, score_docs)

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
        )

        self.assertEqual(len(provider.calls), 1)
        self.assertEqual(len(provider.calls[0].preferences), 1)
        self.assertEqual(provider.calls[0].preferences[0].preference_key, "few-meetings")
        stored = score_docs.find_one({"job_id": str(job_id), "identity_id": str(identity_id)})
        pref_map = {p["preference_key"]: p for p in stored.get("preference_scores", [])}
        self.assertEqual(pref_map["few-meetings"]["score"], 0)
        self.assertIs(pref_map["few-meetings"]["score_available"], False)
        self.assertEqual(pref_map["remote"]["score"], 4)
        self.assertAlmostEqual(stored.get("weighted_score"), 4.0)

    def test_process_scoring_job_reuses_legacy_entry_with_valid_score(self):
        company_id = ObjectId()
        job_id = ObjectId()
        identity_id = ObjectId()
        jobs = FakeCollection(
            docs=[{ "_id": job_id, "company": company_id, "title": "Eng", "description": "desc", "location": "Remote" }]
        )
        companies = FakeCollection(docs=[{"_id": company_id, "name": "Acme"}])
        identities = FakeCollection(
            docs=[{
                "_id": identity_id, "name": "Fab",
                "preferences": [
                    {"key": "remote", "guidance": "Remote", "weight": 2, "enabled": True},
                ],
            }]
        )
        score_docs = FakeCollection(
            docs=[{
                "job_id": str(job_id), "identity_id": str(identity_id),
                "preference_scores": [
                    {"preference_key": "remote", "preference_guidance": "Remote",
                     "preference_weight": 2.0, "score": 5,
                     "scored_at": {"seconds": 100, "nanos": 0}},
                ],
                "scoring_status": "scored",
                "weighted_score": 5.0,
            }]
        )
        provider = FakeDecisionsProvider()
        manager = ScoringRunManager(jobs, score_docs)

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
        )

        self.assertEqual(provider.calls, [])
        stored = score_docs.find_one({"job_id": str(job_id), "identity_id": str(identity_id)})
        entry = stored["preference_scores"][0]
        self.assertEqual(entry["score"], 5)
        self.assertIs(entry["score_available"], True)
        self.assertEqual(entry["scored_at"]["seconds"], 100)
        self.assertAlmostEqual(stored["weighted_score"], 5.0)

    def test_process_scoring_job_marks_failed_on_provider_error(self):
        jobs, companies, identities, score_docs, manager, job_id, identity_id = self._scoring_fixture()
        provider = FailingProvider(RuntimeError("boom"))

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
        )

        stored = score_docs.find_one({"job_id": str(job_id), "identity_id": str(identity_id)})
        self.assertEqual(stored.get("scoring_status"), "failed")


    def test_process_scoring_job_defers_without_failing_on_budget_exception(self):
        jobs, companies, identities, score_docs, manager, job_id, identity_id = self._scoring_fixture()
        provider = FailingProvider(GeminiBudgetExceeded("request_budget_exhausted", 60))

        with self.assertRaises(GeminiBudgetExceeded):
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
            )

        stored = score_docs.find_one({"job_id": str(job_id), "identity_id": str(identity_id)})
        self.assertEqual(stored.get("scoring_status"), "queued")

    def test_process_scoring_job_deferral_preserves_existing_scores(self):
        jobs, companies, identities, score_docs, manager, job_id, identity_id = self._scoring_fixture()
        existing_scores = [
            {
                "preference_key": "remote",
                "preference_guidance": "Old guidance",
                "preference_weight": 2.0,
                "score": 5,
                "score_available": True,
                "scored_at": {"seconds": 100, "nanos": 0},
            },
        ]
        score_docs.docs.append(
            {
                "job_id": str(job_id),
                "identity_id": str(identity_id),
                "scoring_status": "scored",
                "preference_scores": existing_scores,
                "weighted_score": 5.0,
                "weighted_score_available": True,
            }
        )
        provider = FailingProvider(GeminiBudgetExceeded("token_budget_exhausted", 60))

        with self.assertRaises(GeminiBudgetExceeded):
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
            )

        stored = score_docs.find_one({"job_id": str(job_id), "identity_id": str(identity_id)})
        self.assertEqual(stored.get("scoring_status"), "scored")
        self.assertEqual(stored.get("preference_scores"), existing_scores)
        self.assertEqual(stored.get("weighted_score"), 5.0)

    def test_scoring_progress_includes_user_id(self):
        jobs, companies, identities, score_docs, _, job_id, identity_id = self._scoring_fixture()
        manager = ScoringRunManager(jobs, score_docs, user_id="user-42")
        redis_client = FakeRedisClient()
        provider = FakeDecisionsProvider()

        process_scoring_job(
            job_id=str(job_id),
            job_descriptions_col=jobs,
            companies_col=companies,
            identities_col=identities,
            job_preference_scores_col=score_docs,
            redis_client=redis_client,
            scoring_progress_channel="scoring_progress_channel",
            scoring_run_manager=manager,
            decision_provider=provider,
            test_mode=False,
            identity_id=str(identity_id),
        )

        payloads = [json.loads(payload) for _, payload in redis_client.published_messages]
        self.assertTrue(payloads)
        self.assertTrue(all(payload.get("user_id") == "user-42" for payload in payloads))


class DecisionProviderTests(unittest.TestCase):
    def test_missing_credentials_raises(self):
        provider = GeminiDecisionsProvider("gemini-decision-2")
        with patch.dict(os.environ, {}, clear=True):
            with self.assertRaises(MissingCredentialsError):
                provider.resolve_api_key()

    def test_gemini_api_key_fallback_and_models_prefix(self):
        provider = GeminiDecisionsProvider("models/gemini-decision-2")
        with patch.dict(os.environ, {"GEMINI_API_KEY": "fallback"}, clear=True):
            self.assertEqual(provider.resolve_api_key(), "fallback")
        self.assertEqual(provider.model, "gemini-decision-2")
        self.assertEqual(
            provider.endpoint_url(),
            "https://generativelanguage.googleapis.com/v1beta/decisions",
        )

    def test_provider_retries_transient_errors(self):
        sleeps = []
        attempts = {"count": 0}
        real_client = httpx.Client

        def handler(request):
            attempts["count"] += 1
            self.assertEqual(request.headers.get("x-goog-api-key"), "secret-token")
            if attempts["count"] == 1:
                return httpx.Response(503, json={"error": "unavailable"})
            return httpx.Response(
                200,
                json={"answers": {}, "usage": {"total_input_tokens": 1, "total_output_tokens": 1}},
            )

        client = real_client(transport=httpx.MockTransport(handler))
        provider = GeminiDecisionsProvider(
            "gemini-decision-2",
            api_key="secret-token",
            max_retries=2,
            backoff_seconds=0.1,
            client=client,
            sleep=sleeps.append,
        )
        batch = JobBatch(
            job_fingerprint="",
            fingerprint_basis="",
            title="Engineer",
            location="Remote",
            description="Desc",
            input_basis="full_document",
            preferences=[
                PreferenceCase(
                    case_id="c1",
                    job_fingerprint="",
                    fingerprint_basis="",
                    title="Engineer",
                    location="Remote",
                    description="Desc",
                    relevant_snippets=[],
                    rendered_user_prompt="",
                    preference_key="remote",
                    preference_guidance="Remote",
                    expected_score=None,
                    expected_score_available=None,
                )
            ],
        )

        response = provider.score_batch(batch)

        self.assertEqual(attempts["count"], 2)
        self.assertEqual(sleeps, [0.1])
        self.assertEqual(response.payload["answers"], {})

    def test_provider_does_not_retry_non_retryable_4xx(self):
        attempts = {"count": 0}
        real_client = httpx.Client

        def handler(request):
            attempts["count"] += 1
            return httpx.Response(400, json={"error": "bad"})

        client = real_client(transport=httpx.MockTransport(handler))
        provider = GeminiDecisionsProvider(
            "gemini-decision-2",
            api_key="secret-token",
            max_retries=3,
            backoff_seconds=0.1,
            client=client,
            sleep=lambda _: None,
        )
        batch = JobBatch(
            job_fingerprint="",
            fingerprint_basis="",
            title="Engineer",
            location="Remote",
            description="Desc",
            input_basis="full_document",
            preferences=[],
        )
        with self.assertRaises(ProviderHTTPError):
            provider.score_batch(batch)
        self.assertEqual(attempts["count"], 1)


class ConfigResolverTests(unittest.TestCase):
    def test_parse_worker_pool_size_valid_and_fallback(self):
        self.assertEqual(parse_worker_pool_size("2"), 2)
        self.assertEqual(parse_worker_pool_size("not-a-number"), 1)
        self.assertEqual(parse_worker_pool_size("0"), 1)
        self.assertEqual(parse_worker_pool_size("-4"), 1)

    def test_na_threshold_validation(self):
        self.assertEqual(resolve_na_threshold(None), 0.5)
        self.assertEqual(resolve_na_threshold("0.25"), 0.25)
        for value in ("-0.1", "1.1", "nan", "abc"):
            with self.subTest(value=value), self.assertRaises(ValueError):
                resolve_na_threshold(value)

    def test_timeout_and_retry_validation(self):
        self.assertEqual(resolve_timeout_seconds(None), 60.0)
        for value in ("0", "-1", "abc", "inf"):
            with self.subTest(value=value), self.assertRaises(ValueError):
                resolve_timeout_seconds(value)
        self.assertEqual(resolve_max_retries(None), 3)
        self.assertEqual(resolve_max_retries("0"), 0)
        for value in ("-1", "abc"):
            with self.subTest(value=value), self.assertRaises(ValueError):
                resolve_max_retries(value)

    def test_max_description_chars_validation(self):
        self.assertIsNone(resolve_max_description_chars(None))
        self.assertEqual(resolve_max_description_chars("1200"), 1200)
        with self.assertRaises(ValueError):
            resolve_max_description_chars("0")

    def test_max_preferences_and_guidance_chars_validation(self):
        self.assertEqual(resolve_max_preferences(None), 20)
        self.assertEqual(resolve_max_preferences("7"), 7)
        self.assertEqual(resolve_max_guidance_chars(None), 500)
        self.assertEqual(resolve_max_guidance_chars("120"), 120)
        for resolver in (resolve_max_preferences, resolve_max_guidance_chars):
            for value in ("0", "-1", "abc"):
                with self.subTest(resolver=resolver.__name__, value=value), self.assertRaises(ValueError):
                    resolver(value)

    def test_main_fail_fast_without_token_or_with_invalid_threshold(self):
        with patch.dict(os.environ, {"AI_SCORER_TEST_MODE": "0"}, clear=True):
            with self.assertRaises(RuntimeError):
                ai_scorer_module.main()
        with patch.dict(
            os.environ,
            {
                "AI_SCORER_TEST_MODE": "1",
                "AI_SCORER_NA_THRESHOLD": "2.0",
            },
            clear=True,
        ):
            with self.assertRaises(ValueError):
                ai_scorer_module.main()


class DequeueScoringMessageTests(unittest.TestCase):
    def test_dequeue_returns_member_from_bzpopmin_result(self):
        class FakeRedis:
            def __init__(self):
                self.calls = []

            def bzpopmin(self, queues, timeout=0):
                self.calls.append((queues, timeout))
                return (b"job_scoring_queue", b'{"job_id":"j1"}', 1767000000123.0)

        redis_client = FakeRedis()

        member = dequeue_scoring_message(redis_client, "job_scoring_queue", timeout=30)

        self.assertEqual(member, b'{"job_id":"j1"}')
        self.assertEqual(redis_client.calls, [(["job_scoring_queue"], 30)])

    def test_dequeue_returns_none_on_timeout(self):
        class FakeRedis:
            def bzpopmin(self, queues, timeout=0):
                return None

        self.assertIsNone(dequeue_scoring_message(FakeRedis(), "job_scoring_queue"))


class BuildClientTests(unittest.TestCase):
    def test_build_redis_client_applies_socket_timeouts(self):
        with patch.object(ai_scorer_module.redis, "Redis") as mock_redis_cls:
            build_redis_client("redis-host", 6380)

        mock_redis_cls.assert_called_once_with(
            host="redis-host",
            port=6380,
            socket_connect_timeout=5,
            socket_timeout=60,
            socket_keepalive=True,
            health_check_interval=30,
        )

    def test_build_mongo_client_applies_timeouts(self):
        with patch.object(ai_scorer_module, "MongoClient") as mock_mongo_cls:
            build_mongo_client("mongodb://mongo:27017/")

        mock_mongo_cls.assert_called_once_with(
            "mongodb://mongo:27017/",
            connectTimeoutMS=10000,
            serverSelectionTimeoutMS=30000,
            socketTimeoutMS=60000,
        )


class TimestampTests(unittest.TestCase):
    def test_now_timestamp_dict_shape(self):
        ts = now_timestamp_dict()
        self.assertIn("seconds", ts)
        self.assertIn("nanos", ts)
        self.assertIsInstance(ts["seconds"], int)
        self.assertEqual(ts["nanos"], 0)


if __name__ == "__main__":
    unittest.main()
