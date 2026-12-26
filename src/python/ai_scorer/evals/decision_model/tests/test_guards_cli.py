from __future__ import annotations

import json
import os
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

import httpx

from src.python.ai_scorer.evals.decision_model import providers as providers_module
from src.python.ai_scorer.evals.decision_model.artifacts import (
    validate_dataset_purpose,
    write_probabilities_jsonl,
)
from src.python.ai_scorer.evals.decision_model.cli import main
from src.python.ai_scorer.evals.decision_model.extended_metrics import PredictionRecord
from src.python.ai_scorer.evals.decision_model.inputs import (
    FULL_DOCUMENT_BASIS,
    PreferenceCase,
)
from src.python.ai_scorer.job_fingerprint import description_fingerprint


def _write_fixture(path: Path, *, description: str = "Build backend systems for a remote team.") -> str:
    fingerprint, basis = description_fingerprint(description)
    payload = {
        "meta": {
            "fixture_model": "human-reviewed",
            "reference_metrics": {
                "exact_accuracy": 0.5,
                "na_f1": 0.5,
                "mean_abs_error": 1.0,
                "total": 2,
            },
            "reference_run": {"model": "local-reference"},
            "format_version": "4",
        },
        "cases": [
            {
                "case_id": "case-1",
                "job_fingerprint": fingerprint,
                "fingerprint_basis": basis,
                "title": "Backend Engineer",
                "description": description,
                "location": "Remote",
                "preference_key": "backend",
                "preference_guidance": "Prefers backend work",
                "expected_score": 4,
                "expected_score_available": True,
                "rationale": "",
                "tags": [],
            },
            {
                "case_id": "case-2",
                "job_fingerprint": fingerprint,
                "fingerprint_basis": basis,
                "title": "Backend Engineer",
                "description": description,
                "location": "Remote",
                "preference_key": "remote",
                "preference_guidance": "Prefers remote work",
                "expected_score": None,
                "expected_score_available": False,
                "rationale": "",
                "tags": [],
            },
        ],
    }
    path.write_text(json.dumps(payload), encoding="utf-8")
    return fingerprint


class ArtifactIsolationTests(unittest.TestCase):
    def _canonical_fixture(self, directory: str, description: str) -> Path:
        path = Path(directory) / "canonical.json"
        _write_fixture(path, description=description)
        return path

    def test_distillation_refuses_canonical_fingerprint_overlap(self):
        with tempfile.TemporaryDirectory() as directory:
            canonical = self._canonical_fixture(directory, "Canonical promotion job.")
            canonical.write_text(
                canonical.read_text(encoding="utf-8") + "\n",
                encoding="utf-8",
            )
            dataset = Path(directory) / "train.json"
            fingerprint = _write_fixture(dataset, description="Canonical promotion job.")
            cases = [
                PreferenceCase(
                    case_id="c1",
                    job_fingerprint=fingerprint,
                    fingerprint_basis="description",
                    title="Backend Engineer",
                    location="Remote",
                    description="Canonical promotion job.",
                    relevant_snippets=[],
                    rendered_user_prompt="",
                    preference_key="backend",
                    preference_guidance="Prefers backend",
                    expected_score=None,
                    expected_score_available=None,
                    input_basis=FULL_DOCUMENT_BASIS,
                )
            ]
            with self.assertRaises(ValueError) as context:
                validate_dataset_purpose(
                    "distillation",
                    str(dataset),
                    cases,
                    canonical_path=str(canonical),
                    manifest_path=str(Path(directory) / "missing-manifest.json"),
                )
            self.assertIn("promotion-exclusion", str(context.exception))

    def test_distillation_allows_leakage_free_fingerprint(self):
        with tempfile.TemporaryDirectory() as directory:
            canonical = self._canonical_fixture(directory, "Canonical promotion job.")
            dataset_description = "Completely separate training job description."
            dataset = Path(directory) / "train.json"
            fingerprint = _write_fixture(dataset, description=dataset_description)
            cases = [
                PreferenceCase(
                    case_id="c1",
                    job_fingerprint=fingerprint,
                    fingerprint_basis="description",
                    title="Backend Engineer",
                    location="Remote",
                    description=dataset_description,
                    relevant_snippets=[],
                    rendered_user_prompt="",
                    preference_key="backend",
                    preference_guidance="Prefers backend",
                    expected_score=None,
                    expected_score_available=None,
                    input_basis=FULL_DOCUMENT_BASIS,
                )
            ]
            result = validate_dataset_purpose(
                "distillation",
                str(dataset),
                cases,
                canonical_path=str(canonical),
                manifest_path=str(Path(directory) / "missing-manifest.json"),
            )
            self.assertIn("leakage-free", result["promotion_isolation"])

    def test_probability_jsonl_key_and_metadata(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "probabilities.jsonl"
            record = PredictionRecord(
                case_id="case-1",
                job_fingerprint="fp-1",
                fingerprint_basis="description",
                preference_key="backend",
                expected_score=4,
                expected_score_available=True,
                predicted_score=4,
                predicted_available=True,
                distribution={"0": 0.0, "1": 0.0, "2": 0.0, "3": 0.0, "4": 1.0, "5": 0.0, "na": 0.0},
                valid=True,
            )
            metadata = {
                "dataset_sha256": "abc",
                "model": "model",
                "provider": "gemini-decision",
                "question_formulation": "noul+score",
                "input_basis": "full_document",
                "dataset_purpose": "canonical_eval",
                "prompt_metadata_sha256": "def",
                "system_prompt_sha256": "ghi",
            }
            written_path, meta_path = write_probabilities_jsonl(str(path), [record], metadata)
            rows = [
                json.loads(line)
                for line in Path(written_path).read_text(encoding="utf-8").splitlines()
            ]
            sidecar = json.loads(Path(meta_path).read_text(encoding="utf-8"))
        self.assertEqual(len(rows), 1)
        self.assertEqual(rows[0]["case_id"], "case-1")
        self.assertEqual(rows[0]["job_fingerprint"], "fp-1")
        self.assertEqual(rows[0]["fingerprint_basis"], "description")
        self.assertEqual(rows[0]["preference_key"], "backend")
        self.assertEqual(rows[0]["dataset_sha256"], "abc")
        self.assertEqual(rows[0]["prompt_metadata_sha256"], "def")
        self.assertEqual(rows[0]["question_formulation"], "noul+score")
        self.assertEqual(sidecar["model"], "model")


class CliGuardTests(unittest.TestCase):
    def test_dry_run_needs_no_credentials_and_batches_per_job(self):
        with tempfile.TemporaryDirectory() as directory:
            fixture = Path(directory) / "fixture.json"
            output = Path(directory) / "out"
            _write_fixture(fixture)
            with patch.dict(os.environ, {}, clear=True):
                exit_code = main(
                    [
                        "benchmark",
                        "--dataset",
                        str(fixture),
                        "--output-dir",
                        str(output),
                        "--reference-fixture",
                        str(fixture),
                        "--dry-run",
                    ]
                )
            self.assertEqual(exit_code, 0)
            report = json.loads((output / "report.json").read_text(encoding="utf-8"))
            self.assertEqual(report["status"], "dry_run")
            self.assertEqual(len(report["planned_requests"]), 1)
            self.assertEqual(report["planned_requests"][0]["preferences"], ["backend", "remote"])
            self.assertEqual(report["planned_requests"][0]["question_count"], 4)
            self.assertEqual(
                report["planned_requests"][0]["question_types"],
                {"noul": 2, "score": 2},
            )
            self.assertFalse((output / "probabilities.jsonl").exists())

    def test_live_calls_require_allow_paid_calls(self):
        with tempfile.TemporaryDirectory() as directory:
            fixture = Path(directory) / "fixture.json"
            output = Path(directory) / "out"
            _write_fixture(fixture)
            with (
                patch.dict(os.environ, {}, clear=True),
                patch.object(
                    httpx,
                    "Client",
                    side_effect=AssertionError("network should not be called"),
                ),
            ):
                exit_code = main(
                    [
                        "benchmark",
                        "--dataset",
                        str(fixture),
                        "--output-dir",
                        str(output),
                    ]
                )
            self.assertEqual(exit_code, 2)
            self.assertFalse((output / "report.json").exists())

    def test_missing_credentials_fails_clearly(self):
        with tempfile.TemporaryDirectory() as directory:
            fixture = Path(directory) / "fixture.json"
            output = Path(directory) / "out"
            _write_fixture(fixture)
            with (
                patch.dict(os.environ, {}, clear=True),
                patch.object(
                    httpx,
                    "Client",
                    side_effect=AssertionError("network should not be called"),
                ),
            ):
                exit_code = main(
                    [
                        "benchmark",
                        "--dataset",
                        str(fixture),
                        "--output-dir",
                        str(output),
                        "--allow-paid-calls",
                    ]
                )
            self.assertEqual(exit_code, 2)
            self.assertFalse((output / "report.json").exists())

    def test_provider_request_and_mocked_live_run(self):
        with tempfile.TemporaryDirectory() as directory:
            fixture = Path(directory) / "fixture.json"
            output = Path(directory) / "out"
            _write_fixture(fixture)
            captured = {}
            real_client = httpx.Client

            def handler(request: httpx.Request) -> httpx.Response:
                captured["url"] = str(request.url)
                captured["api_key"] = request.headers.get("x-goog-api-key")
                body = json.loads(request.content.decode("utf-8"))
                captured["body"] = body
                answers = {}
                for question_key, question in body["questions"].items():
                    is_remote = "remote" in question["instructions"].lower()
                    if question["type"] == "noul":
                        probability = 0.05 if is_remote else 0.95
                        answers[question_key] = {
                            "confidence": probability,
                            "noul": probability,
                            "type": "noul",
                        }
                    else:
                        probabilities = {
                            "0": 0.0,
                            "1": 0.0,
                            "2": 0.0,
                            "3": 0.0,
                            "4": 0.0,
                            "5": 0.0,
                        }
                        probabilities["4" if not is_remote else "3"] = 1.0
                        answers[question_key] = {
                            "confidence": 0.8,
                            "score": 4.0 if not is_remote else 3.0,
                            "probabilities": probabilities,
                            "type": "score",
                        }
                return httpx.Response(
                    200,
                    json={
                        "answers": answers,
                        "usage": {
                            "total_tokens": 120,
                            "total_input_tokens": 100,
                            "total_output_tokens": 20,
                        },
                    },
                )

            def make_client(*args, **kwargs):
                return real_client(transport=httpx.MockTransport(handler))

            with (
                patch.dict(os.environ, {"GEMINI_TOKEN": "secret-token"}, clear=True),
                patch.object(providers_module.httpx, "Client", side_effect=make_client),
            ):
                exit_code = main(
                    [
                        "benchmark",
                        "--dataset",
                        str(fixture),
                        "--output-dir",
                        str(output),
                        "--reference-fixture",
                        str(fixture),
                        "--allow-paid-calls",
                        "--pricing-input-per-1m",
                        "1.0",
                        "--pricing-output-per-1m",
                        "2.0",
                        "--target-preferences-per-job",
                        "10",
                    ]
                )

            self.assertEqual(exit_code, 0)
            self.assertEqual(captured["api_key"], "secret-token")
            self.assertTrue(captured["url"].endswith("/v1beta/decisions"))
            self.assertEqual(captured["body"]["model"], "gemini-decision-2")
            self.assertEqual(
                captured["body"]["input"].count(
                    "Build backend systems for a remote team."
                ),
                1,
            )
            questions = captured["body"]["questions"]
            self.assertEqual(len(questions), 4)
            self.assertEqual(
                sum(1 for question in questions.values() if question["type"] == "noul"),
                2,
            )
            self.assertEqual(
                sum(1 for question in questions.values() if question["type"] == "score"),
                2,
            )

            report = json.loads((output / "report.json").read_text(encoding="utf-8"))
            self.assertEqual(report["status"], "completed")
            self.assertEqual(len(report["candidate"]["requests"]), 1)
            metrics = report["candidate"]["extended_metrics"]
            self.assertAlmostEqual(metrics["exact_accuracy"], 1.0)
            self.assertAlmostEqual(metrics["na_f1"], 1.0)
            self.assertAlmostEqual(metrics["mean_abs_error"], 0.0)
            self.assertAlmostEqual(metrics["invalid_output_rate"], 0.0)
            self.assertEqual(metrics["input_tokens"], 100)
            self.assertEqual(metrics["output_tokens"], 20)
            self.assertAlmostEqual(report["cost"]["total_cost_usd"], 0.00014)
            self.assertAlmostEqual(report["cost"]["cost_per_1000_jobs_observed"], 0.14)
            self.assertAlmostEqual(report["cost"]["cost_per_1000_jobs_target"], 0.7)
            self.assertIn(
                "stored_local_reference",
                report["baselines"],
            )
            rows = [
                json.loads(line)
                for line in (output / "probabilities.jsonl").read_text(encoding="utf-8").splitlines()
            ]
            self.assertEqual(len(rows), 2)
            self.assertEqual({row["preference_key"] for row in rows}, {"backend", "remote"})
            self.assertTrue(all(row["dataset_purpose"] == "canonical_eval" for row in rows))
            self.assertTrue(all(row["prompt_metadata_sha256"] for row in rows))
            self.assertTrue((output / "probabilities.jsonl.meta.json").exists())
            self.assertTrue((output / "report.md").exists())


class ProviderTests(unittest.TestCase):
    def test_missing_credentials_raises(self):
        provider = providers_module.GeminiDecisionsProvider("model")
        with patch.dict(os.environ, {}, clear=True):
            with self.assertRaises(providers_module.MissingCredentialsError):
                provider.resolve_api_key()

    def test_gemini_api_key_fallback(self):
        provider = providers_module.GeminiDecisionsProvider("model")
        with patch.dict(os.environ, {"GEMINI_API_KEY": "fallback"}, clear=True):
            self.assertEqual(provider.resolve_api_key(), "fallback")

    def test_models_prefix_is_stripped_and_endpoint_is_decisions(self):
        provider = providers_module.GeminiDecisionsProvider("models/gemini-decision-2")
        self.assertEqual(provider.model, "gemini-decision-2")
        self.assertEqual(
            provider.endpoint_url(),
            "https://generativelanguage.googleapis.com/v1beta/decisions",
        )

    def test_custom_decisions_path_and_base_url(self):
        provider = providers_module.GeminiDecisionsProvider(
            "gemini-decision-2",
            base_url="https://example.test/",
            decisions_path="/custom/decisions",
        )
        self.assertEqual(provider.endpoint_url(), "https://example.test/custom/decisions")
