from __future__ import annotations

import unittest

from src.python.ai_scorer.evals.decision_model.cost import (
    Pricing,
    build_cost_report,
    compute_cost,
)
from src.python.ai_scorer.evals.decision_model.extended_metrics import (
    PredictionRecord,
    compute_eval_metrics_dict,
    compute_extended_metrics,
)


def _record(
    case_id,
    expected_score,
    expected_available,
    predicted_score,
    predicted_available,
    *,
    valid=True,
    error=None,
    invalid_reason=None,
    latency_ms=None,
):
    return PredictionRecord(
        case_id=case_id,
        job_fingerprint="fp-1",
        fingerprint_basis="description",
        preference_key="backend",
        expected_score=expected_score,
        expected_score_available=expected_available,
        predicted_score=predicted_score,
        predicted_available=predicted_available,
        valid=valid,
        error=error,
        invalid_reason=invalid_reason,
        latency_ms=latency_ms,
        input_tokens=10,
        output_tokens=2,
    )


class ExtendedMetricsTests(unittest.TestCase):
    def setUp(self):
        self.records = [
            _record("r1", 4, True, 4, True, latency_ms=10),
            _record("r2", 4, True, 3, True, latency_ms=20),
            _record("r3", 2, True, 5, True, latency_ms=30),
            _record("r4", None, False, None, False, latency_ms=40),
            _record("r5", 3, True, None, None, valid=False, invalid_reason="invalid_output", latency_ms=50),
            _record("r6", 3, True, None, None, valid=False, error="provider boom"),
        ]

    def test_extended_metrics_core_values(self):
        metrics = compute_extended_metrics(self.records)
        self.assertEqual(metrics["total"], 6)
        self.assertEqual(metrics["errored"], 1)
        self.assertEqual(metrics["invalid_outputs"], 2)
        self.assertAlmostEqual(metrics["invalid_output_rate"], 2 / 6)
        self.assertAlmostEqual(metrics["exact_accuracy"], 2 / 6)
        self.assertAlmostEqual(metrics["within_one_accuracy"], 2 / 5)
        self.assertAlmostEqual(metrics["numeric_coverage"], 3 / 5)
        self.assertEqual(metrics["mae_pairs"], 3)
        self.assertAlmostEqual(metrics["mean_abs_error"], 4 / 3)
        self.assertAlmostEqual(metrics["na_f1"], 1.0)
        self.assertEqual(metrics["macro_f1_classes"], ["2", "3", "4", "na"])
        self.assertAlmostEqual(metrics["macro_f1"], 5 / 12)
        self.assertIn("1", metrics["zero_support_classes"])
        self.assertIn("0", metrics["zero_support_classes"])
        self.assertIn("5", metrics["zero_support_classes"])
        self.assertEqual(metrics["per_class_f1"]["1"]["support"], 0)
        self.assertAlmostEqual(metrics["per_class_f1"]["4"]["f1"], 2 / 3)
        self.assertAlmostEqual(metrics["p50_latency_ms"], 30.0)
        self.assertAlmostEqual(metrics["p95_latency_ms"], 48.0)
        self.assertEqual(metrics["input_tokens"], 60)

    def test_legacy_eval_metrics_remain_compatible(self):
        eval_metrics = compute_eval_metrics_dict(self.records, "model")
        self.assertEqual(eval_metrics["total"], 6)
        self.assertEqual(eval_metrics["errored"], 2)
        self.assertAlmostEqual(eval_metrics["exact_accuracy"], 2 / 6)
        self.assertIn("na_f1", eval_metrics)
        self.assertIn("score_distribution", eval_metrics)

    def test_empty_records(self):
        metrics = compute_extended_metrics([])
        self.assertEqual(metrics["total"], 0)
        self.assertEqual(metrics["exact_accuracy"], 0.0)
        self.assertIsNone(metrics["p50_latency_ms"])


class CostTests(unittest.TestCase):
    def test_unconfigured_pricing_returns_none_and_warning(self):
        pricing = Pricing()
        self.assertIsNone(
            compute_cost(pricing, input_tokens=100, output_tokens=10, requests=1)
        )
        report = build_cost_report(
            pricing,
            input_tokens=100,
            output_tokens=10,
            requests=1,
            jobs=1,
            preferences=2,
            target_preferences_per_job=10,
        )
        self.assertIsNone(report["cost_per_1000_jobs_observed"])
        self.assertIsNone(report["cost_per_1000_jobs_target"])
        self.assertTrue(report["warnings"])

    def test_configured_pricing_and_scaling(self):
        pricing = Pricing(
            input_usd_per_1m=1.0,
            output_usd_per_1m=2.0,
            usd_per_request=0.01,
        )
        cost = compute_cost(
            pricing,
            input_tokens=1_000_000,
            output_tokens=100_000,
            requests=2,
        )
        self.assertAlmostEqual(cost, 1.0 + 0.2 + 0.02)
        report = build_cost_report(
            pricing,
            input_tokens=1_000_000,
            output_tokens=100_000,
            requests=2,
            jobs=10,
            preferences=20,
            target_preferences_per_job=10,
        )
        self.assertAlmostEqual(report["observed_preferences_per_job"], 2.0)
        self.assertAlmostEqual(report["cost_per_1000_jobs_observed"], 122.0)
        self.assertAlmostEqual(report["cost_per_1000_jobs_target"], 610.0)

    def test_missing_usage_makes_cost_null(self):
        pricing = Pricing(input_usd_per_1m=1.0)
        self.assertIsNone(
            compute_cost(pricing, input_tokens=None, output_tokens=None, requests=1)
        )
        report = build_cost_report(
            pricing,
            input_tokens=None,
            output_tokens=None,
            requests=1,
            jobs=1,
            preferences=1,
            target_preferences_per_job=10,
        )
        self.assertIsNone(report["total_cost_usd"])
        self.assertTrue(report["warnings"])
