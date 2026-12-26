from __future__ import annotations

import unittest

import torch

from src.python.ai_scorer.training.cross_encoder import ID2LABEL, LABEL2ID, NUM_CLASSES
from src.python.ai_scorer.training.cross_encoder.dataset import (
    CrossEncoderRecord,
    parse_jsonl_record,
)
from src.python.ai_scorer.training.cross_encoder.loss import (
    CrossEncoderLoss,
    compute_class_weights,
    ordinal_target_tensor,
)


class CrossEncoderDataTests(unittest.TestCase):
    def _record(self) -> dict:
        return {
            "messages": [
                {"role": "system", "content": "rubric"},
                {
                    "role": "user",
                    "content": (
                        "Preference Guidance: I prefer remote work\n\n"
                        "Job Title: Platform Engineer\n"
                        "Job Location: fully remote\n"
                        "Relevant Context Snippets:\n"
                        "- Build and maintain backend services.\n"
                        "- Work with Kubernetes.\n\n"
                    ),
                },
                {"role": "assistant", "content": "4"},
            ],
            "meta": {
                "case_id": "case-1",
                "job_fingerprint": "jdfp:v1:description:abcd",
                "preference_key": "remote",
                "preference_guidance": "I prefer remote work",
            },
        }

    def test_parse_record_extracts_fields(self):
        record = parse_jsonl_record(self._record())
        self.assertEqual(record.query, "I prefer remote work")
        self.assertEqual(record.title, "Platform Engineer")
        self.assertEqual(record.location, "fully remote")
        self.assertEqual(len(record.snippets), 2)
        self.assertEqual(record.label, "4")
        self.assertEqual(record.label_id, LABEL2ID["4"])

    def test_parse_record_na_label(self):
        raw = self._record()
        raw["messages"][-1]["content"] = "N/A"
        record = parse_jsonl_record(raw)
        self.assertEqual(record.label_id, LABEL2ID["N/A"])

    def test_document_contains_title_location_snippets(self):
        record = parse_jsonl_record(self._record())
        self.assertIn("Job Title: Platform Engineer", record.document)
        self.assertIn("Job Location: fully remote", record.document)
        self.assertIn("Build and maintain backend services.", record.document)

    def test_guidance_fallback_to_meta(self):
        raw = self._record()
        raw["messages"][1]["content"] = raw["messages"][1]["content"].replace(
            "Preference Guidance: I prefer remote work", "Preference Guidance: "
        )
        record = parse_jsonl_record(raw)
        self.assertEqual(record.query, "I prefer remote work")

    def test_document_fallback_when_no_snippets(self):
        raw = self._record()
        raw["messages"][1]["content"] = (
            "Preference Guidance: I prefer remote work\n\n"
            "Job Title: Engineer\n"
            "Job Location: Remote\n"
            "Relevant Context Snippets:\n"
            "- (no relevant snippets available)\n\n"
        )
        record = parse_jsonl_record(raw)
        self.assertEqual(record.snippets, [])
        self.assertIn("(no relevant snippets available)", record.document)


class CrossEncoderLossTests(unittest.TestCase):
    def test_num_classes_is_seven(self):
        self.assertEqual(NUM_CLASSES, 7)

    def test_label_map_round_trip(self):
        for label, label_id in ID2LABEL.items():
            self.assertEqual(LABEL2ID[label_id], label)

    def test_class_weights_are_inverse_frequency(self):
        labels = [0, 0, 0, 1, 6]
        weights = compute_class_weights(labels)
        self.assertEqual(weights.shape[0], NUM_CLASSES)
        # 0 appears 3 times, 1 and 6 appear once → weight of 0 is smaller.
        self.assertLess(float(weights[0]), float(weights[1]))
        self.assertLess(float(weights[0]), float(weights[6]))

    def test_ordinal_targets_isolate_na(self):
        labels = torch.tensor([LABEL2ID["N/A"], 3])
        target = ordinal_target_tensor(labels, alpha=0.2)
        # N/A row is one-hot on the N/A index.
        self.assertAlmostEqual(float(target[0, LABEL2ID["N/A"]]), 1.0)
        self.assertAlmostEqual(float(target[0, 3]), 0.0)
        # Numeric row spreads mass to neighbours only.
        self.assertAlmostEqual(float(target[1, 3]), 0.8)
        self.assertAlmostEqual(float(target[1, 2]), 0.1)
        self.assertAlmostEqual(float(target[1, 4]), 0.1)
        self.assertAlmostEqual(float(target[1, LABEL2ID["N/A"]]), 0.0)

    def test_weighted_ce_loss_forward(self):
        loss_fn = CrossEncoderLoss(class_weights=None, ordinal=False)
        logits = torch.randn(4, NUM_CLASSES)
        labels = torch.tensor([0, 1, 5, 6])
        loss = loss_fn(logits, labels)
        self.assertTrue(torch.isfinite(loss))
        self.assertGreater(float(loss), 0.0)

    def test_ordinal_ce_loss_forward(self):
        loss_fn = CrossEncoderLoss(ordinal=True, alpha=0.15)
        logits = torch.randn(4, NUM_CLASSES)
        labels = torch.tensor([2, 3, 6, 5])
        loss = loss_fn(logits, labels)
        self.assertTrue(torch.isfinite(loss))


if __name__ == "__main__":
    unittest.main()
