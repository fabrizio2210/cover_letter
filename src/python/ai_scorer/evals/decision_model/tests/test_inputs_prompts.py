from __future__ import annotations

import json
import tempfile
import unittest
from pathlib import Path

from src.python.ai_scorer.evals.decision_model.inputs import (
    FULL_DOCUMENT_BASIS,
    SNIPPETS_BASIS,
    PreferenceCase,
    chunk_batches,
    group_cases_by_job,
    load_dataset,
)
from src.python.ai_scorer.evals.decision_model.prompts import (
    SCORE_CRITERIA,
    build_decisions_request,
    prompt_metadata,
)


def _case(case_id, fingerprint, preference_key, **overrides):
    values = {
        "case_id": case_id,
        "job_fingerprint": fingerprint,
        "fingerprint_basis": "description",
        "title": "Backend Engineer",
        "location": "Remote",
        "description": "Build distributed backend services.",
        "relevant_snippets": [],
        "rendered_user_prompt": "",
        "preference_key": preference_key,
        "preference_guidance": f"Prefers {preference_key}",
        "expected_score": 4,
        "expected_score_available": True,
        "input_basis": FULL_DOCUMENT_BASIS,
    }
    values.update(overrides)
    return PreferenceCase(**values)


class InputGroupingTests(unittest.TestCase):
    def test_groups_preferences_by_job_fingerprint(self):
        cases = [
            _case("c1", "fp-1", "backend"),
            _case("c2", "fp-1", "remote"),
            _case("c3", "fp-2", "coding"),
        ]
        batches = group_cases_by_job(cases)
        self.assertEqual([batch.job_fingerprint for batch in batches], ["fp-1", "fp-2"])
        self.assertEqual(
            [case.case_id for case in batches[0].preferences],
            ["c1", "c2"],
        )
        self.assertEqual(len(batches[0].preferences), 2)

    def test_chunks_batches_without_losing_job_context(self):
        cases = [
            _case("c1", "fp-1", "a"),
            _case("c2", "fp-1", "b"),
            _case("c3", "fp-1", "c"),
        ]
        batches = chunk_batches(group_cases_by_job(cases), max_preferences=2)
        self.assertEqual(len(batches), 2)
        self.assertEqual([len(batch.preferences) for batch in batches], [2, 1])
        self.assertTrue(all(batch.job_fingerprint == "fp-1" for batch in batches))

    def test_load_dataset_detects_full_document_fixture(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "fixture.json"
            path.write_text(
                json.dumps(
                    {
                        "meta": {"fixture_model": "human"},
                        "cases": [
                            {
                                "case_id": "c1",
                                "job_fingerprint": "fp-1",
                                "fingerprint_basis": "description",
                                "title": "Engineer",
                                "location": "Remote",
                                "description": "Build backend systems.",
                                "preference_key": "backend",
                                "preference_guidance": "Prefers backend",
                                "expected_score": 4,
                                "expected_score_available": True,
                            }
                        ],
                    }
                ),
                encoding="utf-8",
            )
            cases, basis = load_dataset(str(path))
        self.assertEqual(basis, FULL_DOCUMENT_BASIS)
        self.assertEqual(cases[0].description, "Build backend systems.")

    def test_load_dataset_reads_production_jsonl_snippets(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "train.jsonl"
            record = {
                "messages": [
                    {"role": "system", "content": "system"},
                    {
                        "role": "user",
                        "content": (
                            "Preference Guidance: Prefers backend\n\n"
                            "Job Title: Engineer\n"
                            "Job Location: Remote\n"
                            "Relevant Context Snippets:\n"
                            "- Build backend APIs\n"
                        ),
                    },
                    {"role": "assistant", "content": "4"},
                ],
                "meta": {
                    "case_id": "c1",
                    "job_fingerprint": "fp-1",
                    "fingerprint_basis": "description",
                    "preference_key": "backend",
                    "preference_guidance": "Prefers backend",
                    "snippet_count": 1,
                },
            }
            path.write_text(json.dumps(record) + "\n", encoding="utf-8")
            cases, basis = load_dataset(str(path))
        self.assertEqual(basis, SNIPPETS_BASIS)
        self.assertEqual(cases[0].relevant_snippets, ["Build backend APIs"])
        self.assertTrue(cases[0].rendered_user_prompt.startswith("Preference Guidance:"))
        self.assertEqual(cases[0].expected_score, 4)
        self.assertTrue(cases[0].expected_score_available)


class DecisionsRequestTests(unittest.TestCase):
    def test_full_document_request_uses_shared_input_and_two_questions_per_preference(self):
        cases = [
            _case("c1", "fp-1", "backend"),
            _case("c2", "fp-1", "remote"),
        ]
        batch = group_cases_by_job(cases)[0]
        body, question_map = build_decisions_request(batch, "gemini-decision-2")
        self.assertEqual(body["model"], "gemini-decision-2")
        self.assertEqual(body["input"].count("Build distributed backend services."), 1)
        self.assertIn("Title: Backend Engineer", body["input"])
        self.assertIn("Location: Remote", body["input"])
        questions = body["questions"]
        self.assertEqual(len(questions), 4)
        self.assertEqual(len(question_map), 4)

        noul_keys = [key for key in questions if key.endswith("__noul")]
        score_keys = [key for key in questions if key.endswith("__score")]
        self.assertEqual(len(noul_keys), 2)
        self.assertEqual(len(score_keys), 2)
        self.assertTrue(all(questions[key]["type"] == "noul" for key in noul_keys))
        self.assertTrue(all(questions[key]["type"] == "score" for key in score_keys))

        sample_score = questions[score_keys[0]]
        self.assertEqual(sample_score["criteria"], list(SCORE_CRITERIA))
        self.assertEqual(len(sample_score["criteria"]), 6)
        self.assertIn("Prefers ", sample_score["instructions"])
        sample_noul = questions[noul_keys[0]]
        self.assertIn("true_description", sample_noul["criteria"])
        self.assertIn("false_description", sample_noul["criteria"])
        self.assertIn("Prefers ", sample_noul["instructions"])
        self.assertNotIn("preference_key", json.dumps(body))
        self.assertIn("p0__noul", questions)
        self.assertIn("p0__score", questions)

    def test_snippets_request_combines_production_snippet_blocks(self):
        case = _case(
            "c1",
            "fp-1",
            "backend",
            relevant_snippets=["Build backend APIs", "Own infrastructure"],
            input_basis=SNIPPETS_BASIS,
        )
        batch = group_cases_by_job([case])[0]
        body, question_map = build_decisions_request(batch, "gemini-decision-2")
        self.assertIn("[group: p0]", body["input"])
        self.assertIn("Preference Guidance: Prefers backend", body["input"])
        self.assertIn("Job Title: Backend Engineer", body["input"])
        self.assertIn("Job Location: Remote", body["input"])
        self.assertIn(
            "Relevant Context Snippets:\n- Build backend APIs\n- Own infrastructure",
            body["input"],
        )
        self.assertNotIn("Description:", body["input"])
        self.assertNotIn("Build distributed backend services.", body["input"])
        for key in body["questions"]:
            self.assertIn("[group: p0]", body["questions"][key]["instructions"])
        self.assertTrue(all(meta["group_id"] == "p0" for meta in question_map.values()))

    def test_snippets_request_preserves_rendered_production_prompt(self):
        case = _case(
            "c1",
            "fp-1",
            "backend",
            relevant_snippets=["Build backend APIs"],
            rendered_user_prompt=(
                "Preference Guidance: Prefers backend\n\n"
                "Job Title: Rendered Title\n"
                "Job Location: Rendered Location\n"
                "Relevant Context Snippets:\n- Build backend APIs\n"
            ),
            input_basis=SNIPPETS_BASIS,
        )
        batch = group_cases_by_job([case])[0]
        body, _ = build_decisions_request(batch, "gemini-decision-2")
        self.assertIn("Job Title: Rendered Title", body["input"])
        self.assertIn("Job Location: Rendered Location", body["input"])

    def test_question_map_maps_back_to_case_ids(self):
        cases = [
            _case("case-a", "fp-1", "backend"),
            _case("case-b", "fp-1", "remote"),
        ]
        batch = group_cases_by_job(cases)[0]
        body, question_map = build_decisions_request(batch, "gemini-decision-2")
        mapped_cases = {meta["case_id"] for meta in question_map.values()}
        self.assertEqual(mapped_cases, {"case-a", "case-b"})
        for key, meta in question_map.items():
            self.assertIn(key, body["questions"])

    def test_prompt_metadata_hashes_are_stable_and_basis_sensitive(self):
        full = prompt_metadata(FULL_DOCUMENT_BASIS)
        same = prompt_metadata(FULL_DOCUMENT_BASIS)
        snippets = prompt_metadata(SNIPPETS_BASIS)
        self.assertEqual(full, same)
        self.assertEqual(full["question_formulation"], "noul+score")
        self.assertNotEqual(
            full["prompt_metadata_sha256"],
            snippets["prompt_metadata_sha256"],
        )
        self.assertEqual(len(full["prompt_metadata_sha256"]), 64)
