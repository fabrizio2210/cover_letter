from __future__ import annotations

import unittest

from src.python.ai_scorer.evals.decision_model.parsing import (
    CANONICAL_LABELS,
    decode_noul_score_distribution,
    normalize_distribution,
    parse_decisions_response,
    validate_na_threshold,
)


def _question_map(case_id="case-1", preference_key="remote_italy"):
    return {
        f"{preference_key}__noul": {
            "case_id": case_id,
            "preference_key": preference_key,
            "type": "noul",
        },
        f"{preference_key}__score": {
            "case_id": case_id,
            "preference_key": preference_key,
            "type": "score",
        },
    }


class NormalizationTests(unittest.TestCase):
    def test_normalize_distribution_normalizes_and_fills_missing_classes(self):
        distribution = normalize_distribution({"0": 1, "5": 3}, CANONICAL_LABELS)
        self.assertEqual(set(distribution), set(CANONICAL_LABELS))
        self.assertAlmostEqual(sum(distribution.values()), 1.0)
        self.assertAlmostEqual(distribution["0"], 0.25)
        self.assertAlmostEqual(distribution["5"], 0.75)
        self.assertAlmostEqual(distribution["na"], 0.0)

    def test_normalize_distribution_rejects_negative_or_zero_mass(self):
        with self.assertRaises(ValueError):
            normalize_distribution({"0": -1, "1": 2}, CANONICAL_LABELS)
        with self.assertRaises(ValueError):
            normalize_distribution({"0": 0, "1": 0}, CANONICAL_LABELS)
        with self.assertRaises(ValueError):
            normalize_distribution({"0": "x"}, CANONICAL_LABELS)


class HierarchicalDecodingTests(unittest.TestCase):
    def _regression_distribution(self):
        return {
            "0": 0.11159959930107277,
            "1": 0.2638321091280909,
            "2": 0.13878122855235675,
            "3": 0.010486906685282913,
            "4": 0.0016967371199198933,
            "5": 0.00031374988803569353,
            "na": 0.4732896693252411,
        }

    def test_regression_flat_argmax_na_but_noul_gate_available_predicts_one(self):
        distribution = self._regression_distribution()
        before = dict(distribution)
        label, score, available = decode_noul_score_distribution(distribution)
        self.assertEqual(label, "1")
        self.assertEqual(score, 1)
        self.assertTrue(available)
        self.assertEqual(distribution, before)
        self.assertAlmostEqual(sum(distribution.values()), 1.0)

    def test_boundary_p_na_equal_to_threshold_decodes_na(self):
        distribution = {
            "0": 0.2,
            "1": 0.1,
            "2": 0.1,
            "3": 0.05,
            "4": 0.03,
            "5": 0.02,
            "na": 0.5,
        }
        label, score, available = decode_noul_score_distribution(
            distribution,
            na_threshold=0.5,
        )
        self.assertEqual(label, "na")
        self.assertIsNone(score)
        self.assertFalse(available)

    def test_just_below_threshold_selects_numeric_argmax(self):
        distribution = {
            "0": 0.1,
            "1": 0.3,
            "2": 0.09,
            "3": 0.01,
            "4": 0.0,
            "5": 0.0,
            "na": 0.499999,
        }
        label, score, available = decode_noul_score_distribution(
            distribution,
            na_threshold=0.5,
        )
        self.assertEqual(label, "1")
        self.assertEqual(score, 1)
        self.assertTrue(available)

    def test_custom_threshold_changes_gate(self):
        distribution = {
            "0": 0.1,
            "1": 0.2,
            "2": 0.1,
            "3": 0.05,
            "4": 0.0,
            "5": 0.0,
            "na": 0.55,
        }
        default_label, _, _ = decode_noul_score_distribution(distribution)
        self.assertEqual(default_label, "na")
        custom_label, custom_score, available = decode_noul_score_distribution(
            distribution,
            na_threshold=0.6,
        )
        self.assertEqual(custom_label, "1")
        self.assertEqual(custom_score, 1)
        self.assertTrue(available)
        strict_label, _, _ = decode_noul_score_distribution(
            distribution,
            na_threshold=0.3,
        )
        self.assertEqual(strict_label, "na")

    def test_invalid_threshold_rejected(self):
        distribution = self._regression_distribution()
        for value in (-0.1, 1.1, float("nan"), float("inf")):
            with self.assertRaises(ValueError):
                validate_na_threshold(value)
            with self.assertRaises(ValueError):
                decode_noul_score_distribution(distribution, na_threshold=value)

    def test_missing_or_negative_distribution_class_rejected(self):
        with self.assertRaises(ValueError):
            decode_noul_score_distribution({"na": 0.5})
        bad = self._regression_distribution()
        bad["1"] = -0.1
        with self.assertRaises(ValueError):
            decode_noul_score_distribution(bad)

    def test_numeric_argmax_never_selects_na(self):
        distribution = {
            "0": 0.01,
            "1": 0.1,
            "2": 0.2,
            "3": 0.15,
            "4": 0.02,
            "5": 0.01,
            "na": 0.51,
        }
        label, score, available = decode_noul_score_distribution(
            distribution,
            na_threshold=0.52,
        )
        self.assertEqual(label, "2")
        self.assertEqual(score, 2)
        self.assertTrue(available)


class DecisionsResponseParsingTests(unittest.TestCase):
    def test_parses_captured_decision_response(self):
        payload = {
            "answers": {
                "remote_italy__noul": {
                    "confidence": 0.8942163810974633,
                    "noul": 0.8942163810974633,
                    "type": "noul",
                },
                "remote_italy__score": {
                    "confidence": 0.7192323379657684,
                    "score": 3.567602984714129,
                    "probabilities": {
                        "1": 0.012624095918883022,
                        "5": 0.11162745919914432,
                        "3": 0.36833601028978386,
                        "2": 0.06216998620207798,
                        "0": 0.0033690510086064633,
                        "4": 0.4418733973815042,
                    },
                    "legend": {
                        "0": "0 - None",
                        "4": "4 - Strong",
                        "5": "5 - Heavy",
                        "1": "1 - Minimal",
                        "2": "2 - Light",
                        "3": "3 - Moderate",
                    },
                    "type": "score",
                },
            }
        }
        parsed = parse_decisions_response(payload, _question_map())["case-1"]
        self.assertTrue(parsed.valid)
        self.assertEqual(parsed.preference_key, "remote_italy")
        self.assertEqual(parsed.label, "4")
        self.assertEqual(parsed.score, 4)
        self.assertTrue(parsed.score_available)
        self.assertAlmostEqual(sum(parsed.distribution.values()), 1.0)
        self.assertAlmostEqual(parsed.distribution["na"], 1.0 - 0.8942163810974633)
        self.assertAlmostEqual(
            parsed.distribution["4"],
            0.8942163810974633 * 0.4418733973815042,
        )
        self.assertAlmostEqual(parsed.noul_confidence, 0.8942163810974633)
        self.assertAlmostEqual(parsed.score_mean, 3.567602984714129)
        self.assertAlmostEqual(parsed.score_confidence, 0.7192323379657684)

    def test_noul_confidence_fallback_when_noul_field_missing(self):
        payload = {
            "answers": {
                "remote_italy__noul": {"confidence": 0.25, "type": "noul"},
                "remote_italy__score": {
                    "probabilities": {"2": 0.5, "3": 0.5},
                    "type": "score",
                },
            }
        }
        parsed = parse_decisions_response(payload, _question_map())["case-1"]
        self.assertTrue(parsed.valid)
        self.assertAlmostEqual(parsed.distribution["na"], 0.75)
        self.assertEqual(parsed.label, "na")
        self.assertFalse(parsed.score_available)
        self.assertIsNone(parsed.score)

    def test_missing_noul_answer_is_invalid(self):
        payload = {
            "answers": {
                "remote_italy__score": {
                    "probabilities": {"4": 1.0},
                    "type": "score",
                }
            }
        }
        parsed = parse_decisions_response(payload, _question_map())["case-1"]
        self.assertFalse(parsed.valid)
        self.assertIn("missing_noul_answer", parsed.invalid_reason)

    def test_missing_score_answer_is_invalid(self):
        payload = {
            "answers": {
                "remote_italy__noul": {"noul": 0.9, "type": "noul"},
            }
        }
        parsed = parse_decisions_response(payload, _question_map())["case-1"]
        self.assertFalse(parsed.valid)
        self.assertIn("missing_score_answer", parsed.invalid_reason)

    def test_invalid_score_probabilities_are_flagged(self):
        payload = {
            "answers": {
                "remote_italy__noul": {"noul": 0.9, "type": "noul"},
                "remote_italy__score": {
                    "probabilities": {"4": -1.0},
                    "type": "score",
                },
            }
        }
        parsed = parse_decisions_response(payload, _question_map())["case-1"]
        self.assertFalse(parsed.valid)
        self.assertIn("invalid_score_answer", parsed.invalid_reason)

    def test_wrong_answer_types_are_flagged(self):
        payload = {
            "answers": {
                "remote_italy__noul": {"noul": 0.9, "type": "score"},
                "remote_italy__score": {"probabilities": {"4": 1.0}, "type": "noul"},
            }
        }
        parsed = parse_decisions_response(payload, _question_map())["case-1"]
        self.assertFalse(parsed.valid)
        self.assertIn("invalid_noul_answer", parsed.invalid_reason)

    def test_invalid_response_payload_marks_all_cases_invalid(self):
        question_map = {
            **_question_map("case-1", "remote_italy"),
            **_question_map("case-2", "backend"),
        }
        parsed = parse_decisions_response({}, question_map)
        self.assertEqual(set(parsed), {"case-1", "case-2"})
        self.assertTrue(all(not item.valid for item in parsed.values()))
        self.assertTrue(
            all(item.invalid_reason == "invalid_response_payload" for item in parsed.values())
        )

    def test_parse_forwards_custom_threshold_to_hierarchical_decoder(self):
        payload = {
            "answers": {
                "remote_italy__noul": {"noul": 0.6, "type": "noul"},
                "remote_italy__score": {
                    "probabilities": {"1": 0.3, "2": 0.2},
                    "type": "score",
                },
            }
        }
        default = parse_decisions_response(payload, _question_map())["case-1"]
        self.assertTrue(default.score_available)
        self.assertEqual(default.label, "1")
        strict = parse_decisions_response(
            payload,
            _question_map(),
            na_threshold=0.4,
        )["case-1"]
        self.assertFalse(strict.score_available)
        self.assertEqual(strict.label, "na")
        self.assertAlmostEqual(strict.distribution["na"], 0.4)
