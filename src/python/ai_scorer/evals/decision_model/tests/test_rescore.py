from __future__ import annotations

import json
import tempfile
import unittest
from pathlib import Path

from src.python.ai_scorer.evals.decision_model.cli import main
from src.python.ai_scorer.evals.decision_model.rescore import rescore_probabilities


REGRESSION_DISTRIBUTION = {
    "0": 0.11159959930107277,
    "1": 0.2638321091280909,
    "2": 0.13878122855235675,
    "3": 0.010486906685282913,
    "4": 0.0016967371199198933,
    "5": 0.00031374988803569353,
    "na": 0.4732896693252411,
}


def _write_fixture(path: Path) -> None:
    cases = [
        {
            "case_id": "c1",
            "job_fingerprint": "fp-1",
            "fingerprint_basis": "description",
            "title": "Engineer",
            "description": "Build backend systems.",
            "location": "Remote",
            "preference_key": "coding",
            "preference_guidance": "Prefers coding",
            "expected_score": 2,
            "expected_score_available": True,
            "rationale": "",
            "tags": [],
        },
        {
            "case_id": "c2",
            "job_fingerprint": "fp-1",
            "fingerprint_basis": "description",
            "title": "Engineer",
            "description": "Build backend systems.",
            "location": "Remote",
            "preference_key": "backend",
            "preference_guidance": "Prefers backend",
            "expected_score": 4,
            "expected_score_available": True,
            "rationale": "",
            "tags": [],
        },
        {
            "case_id": "c3",
            "job_fingerprint": "fp-1",
            "fingerprint_basis": "description",
            "title": "Engineer",
            "description": "Build backend systems.",
            "location": "Remote",
            "preference_key": "remote",
            "preference_guidance": "Prefers remote",
            "expected_score": None,
            "expected_score_available": False,
            "rationale": "",
            "tags": [],
        },
    ]
    path.write_text(
        json.dumps(
            {
                "meta": {
                    "fixture_model": "human-reviewed",
                    "reference_metrics": {},
                    "format_version": "4",
                },
                "cases": cases,
            }
        ),
        encoding="utf-8",
    )


def _write_probabilities(path: Path) -> None:
    rows = [
        {
            "case_id": "c1",
            "job_fingerprint": "fp-1",
            "fingerprint_basis": "description",
            "preference_key": "coding",
            "predicted_label": "N/A",
            "predicted_score": None,
            "predicted_available": False,
            "probabilities": dict(REGRESSION_DISTRIBUTION),
            "valid": True,
            "invalid_reason": None,
            "latency_ms": 402.5,
            "input_tokens": 476.5,
            "output_tokens": 0.0,
            "noul_confidence": 0.5267103306747589,
            "score_mean": 1.103473674920962,
            "score_confidence": 0.7714920113127706,
        },
        {
            "case_id": "c2",
            "job_fingerprint": "fp-1",
            "fingerprint_basis": "description",
            "preference_key": "backend",
            "predicted_label": "4",
            "predicted_score": 4,
            "predicted_available": True,
            "probabilities": {
                "0": 0.0,
                "1": 0.0,
                "2": 0.0,
                "3": 0.0,
                "4": 0.95,
                "5": 0.0,
                "na": 0.05,
            },
            "valid": True,
            "invalid_reason": None,
        },
        {
            "case_id": "c3",
            "job_fingerprint": "fp-1",
            "fingerprint_basis": "description",
            "preference_key": "remote",
            "predicted_label": "N/A",
            "predicted_score": None,
            "predicted_available": False,
            "probabilities": {
                "0": 0.0,
                "1": 0.1,
                "2": 0.0,
                "3": 0.0,
                "4": 0.0,
                "5": 0.0,
                "na": 0.9,
            },
            "valid": True,
            "invalid_reason": None,
        },
    ]
    path.write_text(
        "\n".join(json.dumps(row) for row in rows) + "\n",
        encoding="utf-8",
    )
    meta = {
        "provider": "gemini-decision",
        "model": "gemini-decision-2",
        "question_formulation": "noul+score",
        "input_basis": "full_document",
        "dataset_purpose": "canonical_eval",
        "prompt_metadata_sha256": "prompt-hash",
        "system_prompt_sha256": "system-hash",
    }
    Path(str(path) + ".meta.json").write_text(
        json.dumps(meta),
        encoding="utf-8",
    )


class OfflineRescoreTests(unittest.TestCase):
    def test_rescore_regression_case_and_metrics(self):
        with tempfile.TemporaryDirectory() as directory:
            fixture = Path(directory) / "fixture.json"
            probabilities = Path(directory) / "probabilities.jsonl"
            output = Path(directory) / "out"
            _write_fixture(fixture)
            _write_probabilities(probabilities)

            result = rescore_probabilities(
                str(probabilities),
                str(fixture),
                str(output),
                na_threshold=0.5,
            )

            rows = result["rows"]
            self.assertEqual(rows[0]["case_id"], "c1")
            self.assertEqual(rows[0]["predicted_label"], "1")
            self.assertEqual(rows[0]["predicted_score"], 1)
            self.assertTrue(rows[0]["predicted_available"])
            self.assertEqual(rows[0]["probabilities"], REGRESSION_DISTRIBUTION)
            self.assertEqual(rows[0]["decoding_na_threshold"], 0.5)
            self.assertEqual(rows[1]["predicted_label"], "4")
            self.assertEqual(rows[2]["predicted_label"], "N/A")

            metrics = result["report"]["candidate"]["extended_metrics"]
            self.assertAlmostEqual(metrics["exact_accuracy"], 2 / 3)
            self.assertAlmostEqual(metrics["within_one_accuracy"], 1.0)
            self.assertAlmostEqual(metrics["mean_abs_error"], 0.5)
            self.assertAlmostEqual(metrics["na_f1"], 1.0)
            self.assertAlmostEqual(metrics["numeric_coverage"], 1.0)
            self.assertAlmostEqual(metrics["invalid_output_rate"], 0.0)

            self.assertTrue(Path(result["report_path"]).exists())
            self.assertTrue(Path(result["markdown_path"]).exists())
            self.assertTrue(Path(result["rescored_probabilities_path"]).exists())
            report = json.loads(Path(result["report_path"]).read_text(encoding="utf-8"))
            self.assertEqual(report["status"], "rescored")
            self.assertEqual(report["meta"]["decoding"]["na_threshold"], 0.5)
            self.assertEqual(report["meta"]["decoding"]["numeric_decoding"], "argmax")

    def test_rescore_custom_threshold_decodes_regression_row_as_na(self):
        with tempfile.TemporaryDirectory() as directory:
            fixture = Path(directory) / "fixture.json"
            probabilities = Path(directory) / "probabilities.jsonl"
            output = Path(directory) / "out"
            _write_fixture(fixture)
            _write_probabilities(probabilities)
            result = rescore_probabilities(
                str(probabilities),
                str(fixture),
                str(output),
                na_threshold=0.4,
            )
            self.assertEqual(result["rows"][0]["predicted_label"], "N/A")
            self.assertIsNone(result["rows"][0]["predicted_score"])
            self.assertFalse(result["rows"][0]["predicted_available"])

    def test_rescore_cli_writes_artifacts(self):
        with tempfile.TemporaryDirectory() as directory:
            fixture = Path(directory) / "fixture.json"
            probabilities = Path(directory) / "probabilities.jsonl"
            output = Path(directory) / "out"
            _write_fixture(fixture)
            _write_probabilities(probabilities)
            exit_code = main(
                [
                    "rescore",
                    "--probabilities",
                    str(probabilities),
                    "--dataset",
                    str(fixture),
                    "--output-dir",
                    str(output),
                    "--na-threshold",
                    "0.5",
                ]
            )
            self.assertEqual(exit_code, 0)
            report = json.loads((output / "report.json").read_text(encoding="utf-8"))
            self.assertEqual(
                report["candidate"]["extended_metrics"]["na_f1"],
                1.0,
            )
            rows = [
                json.loads(line)
                for line in (output / "rescored_probabilities.jsonl")
                .read_text(encoding="utf-8")
                .splitlines()
            ]
            self.assertEqual(rows[0]["predicted_label"], "1")
