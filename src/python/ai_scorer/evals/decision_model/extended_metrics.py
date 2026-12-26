from __future__ import annotations

import math
from dataclasses import dataclass, field
from typing import Any, Optional

from src.python.ai_scorer.evals.decision_model.parsing import (
    CANONICAL_LABELS,
    NUMERIC_LABELS,
)
from src.python.ai_scorer.evals.metrics import CaseResult, compute_metrics

EXPECTED_NA = "na"


@dataclass
class PredictionRecord:
    case_id: str
    job_fingerprint: str
    fingerprint_basis: str
    preference_key: str
    expected_score: Optional[int]
    expected_score_available: Optional[bool]
    predicted_score: Optional[int]
    predicted_available: Optional[bool]
    distribution: Optional[dict[str, float]] = None
    valid: bool = True
    error: Optional[str] = None
    invalid_reason: Optional[str] = None
    latency_ms: Optional[float] = None
    input_tokens: Optional[float] = None
    output_tokens: Optional[float] = None
    input_basis: str = "full_document"
    tags: list = field(default_factory=list)
    noul_confidence: Optional[float] = None
    score_mean: Optional[float] = None
    score_confidence: Optional[float] = None


def _percentile(values: list[float], p: float) -> float:
    ordered = sorted(values)
    k = (len(ordered) - 1) * p / 100.0
    low = int(k)
    high = min(low + 1, len(ordered) - 1)
    return ordered[low] + (ordered[high] - ordered[low]) * (k - low)


def _expected_label(record: PredictionRecord) -> Optional[str]:
    if record.expected_score_available is None:
        return None
    if record.expected_score_available:
        if record.expected_score is None:
            return None
        return str(record.expected_score)
    return EXPECTED_NA


def _predicted_label(record: PredictionRecord) -> Optional[str]:
    if record.error is not None:
        return None
    if not record.valid:
        return None
    if record.predicted_available is None:
        return None
    if not record.predicted_available:
        return EXPECTED_NA
    if record.predicted_score is None:
        return None
    return str(record.predicted_score)


def _prf(tp: int, fp: int, fn: int) -> tuple[float, float, float]:
    precision = tp / (tp + fp) if (tp + fp) > 0 else 0.0
    recall = tp / (tp + fn) if (tp + fn) > 0 else 0.0
    f1 = (
        2 * precision * recall / (precision + recall)
        if (precision + recall) > 0
        else 0.0
    )
    return precision, recall, f1


def compute_extended_metrics(records: list[PredictionRecord]) -> dict[str, Any]:
    total = len(records)
    errored = sum(1 for record in records if record.error is not None)
    invalid = sum(
        1
        for record in records
        if record.error is not None or not record.valid
    )

    exact_matches = 0
    expected_numeric = 0
    within_one_matches = 0
    mae_pairs = 0
    abs_error_sum = 0.0
    predicted_numeric = 0

    expected_labels: dict[str, int] = {label: 0 for label in CANONICAL_LABELS}
    predicted_labels: dict[str, int] = {label: 0 for label in CANONICAL_LABELS}
    confusion: dict[str, dict[str, int]] = {label: {} for label in CANONICAL_LABELS}

    na_tp = na_fp = na_fn = 0

    for record in records:
        expected = _expected_label(record)
        predicted = _predicted_label(record)
        valid = predicted is not None
        if expected is not None:
            expected_labels[expected] += 1
            if predicted is not None:
                confusion[expected][predicted] = confusion[expected].get(predicted, 0) + 1
        if predicted is not None:
            predicted_labels[predicted] += 1

        if expected is not None and record.expected_score_available:
            expected_numeric += 1
        if valid and predicted != EXPECTED_NA:
            predicted_numeric += 1

        if valid and expected is not None and predicted == expected:
            exact_matches += 1

        if record.expected_score_available and record.expected_score is not None:
            if valid and predicted != EXPECTED_NA and record.predicted_score is not None:
                diff = abs(record.expected_score - record.predicted_score)
                mae_pairs += 1
                abs_error_sum += diff
                if diff <= 1:
                    within_one_matches += 1

        expected_na = expected == EXPECTED_NA
        predicted_na = valid and predicted == EXPECTED_NA
        if predicted_na and expected_na:
            na_tp += 1
        elif predicted_na and not expected_na:
            na_fp += 1
        elif not predicted_na and expected_na:
            na_fn += 1

    per_class: dict[str, dict[str, Any]] = {}
    macro_f1_classes: list[str] = []
    zero_support_classes: list[str] = []
    for label in CANONICAL_LABELS:
        support = expected_labels[label]
        tp = confusion[label].get(label, 0)
        predicted_total = predicted_labels[label]
        fp = predicted_total - tp
        fn = support - tp
        precision, recall, f1 = _prf(tp, fp, fn)
        per_class[label] = {
            "support": support,
            "predicted": predicted_total,
            "precision": precision,
            "recall": recall,
            "f1": f1,
        }
        if support > 0:
            macro_f1_classes.append(label)
        else:
            zero_support_classes.append(label)

    macro_f1 = (
        sum(per_class[label]["f1"] for label in macro_f1_classes) / len(macro_f1_classes)
        if macro_f1_classes
        else 0.0
    )
    na_precision, na_recall, na_f1 = _prf(na_tp, na_fp, na_fn)

    latencies = [
        record.latency_ms
        for record in records
        if record.latency_ms is not None and record.error is None
    ]
    mean_latency = sum(latencies) / len(latencies) if latencies else None
    p50_latency = _percentile(latencies, 50) if latencies else None
    p95_latency = _percentile(latencies, 95) if latencies else None
    total_latency = sum(latencies) if latencies else None

    def _token_sum(attribute: str) -> Optional[int]:
        values = [
            getattr(record, attribute)
            for record in records
            if getattr(record, attribute) is not None
        ]
        if not values:
            return None
        return int(round(sum(values)))

    score_distribution = {
        **{label: predicted_labels[label] for label in NUMERIC_LABELS},
        "na": predicted_labels[EXPECTED_NA],
        "invalid": sum(
            1 for record in records if record.error is None and not record.valid
        ),
        "error": errored,
    }

    return {
        "total": total,
        "errored": errored,
        "valid": total - invalid,
        "invalid_outputs": invalid,
        "invalid_output_rate": (invalid / total) if total else 0.0,
        "exact_accuracy": (exact_matches / total) if total else 0.0,
        "within_one_accuracy": (
            within_one_matches / expected_numeric if expected_numeric else 0.0
        ),
        "macro_f1": macro_f1,
        "macro_f1_classes": macro_f1_classes,
        "zero_support_classes": zero_support_classes,
        "per_class_f1": per_class,
        "na_precision": na_precision,
        "na_recall": na_recall,
        "na_f1": na_f1,
        "mean_abs_error": (abs_error_sum / mae_pairs) if mae_pairs else 0.0,
        "mae_pairs": mae_pairs,
        "numeric_coverage": (
            predicted_numeric / expected_numeric if expected_numeric else 0.0
        ),
        "mean_latency_ms": mean_latency,
        "p50_latency_ms": p50_latency,
        "p95_latency_ms": p95_latency,
        "total_latency_ms": total_latency,
        "score_distribution": score_distribution,
        "input_tokens": _token_sum("input_tokens"),
        "output_tokens": _token_sum("output_tokens"),
        "class_support_note": (
            f"Classes with zero golden support: {', '.join(zero_support_classes)}"
            if zero_support_classes
            else "All classes have golden support"
        ),
    }


def records_to_case_results(records: list[PredictionRecord], model: str) -> list[CaseResult]:
    results = []
    for record in records:
        error = record.error
        actual_score = record.predicted_score
        actual_available = record.predicted_available
        if error is None and not record.valid:
            error = record.invalid_reason or "invalid_output"
        results.append(
            CaseResult(
                case_id=record.case_id,
                model=model,
                expected_score=record.expected_score,
                expected_score_available=record.expected_score_available,
                actual_score=actual_score,
                actual_score_available=actual_available,
                error=error,
                latency_ms=record.latency_ms,
            )
        )
    return results


def compute_eval_metrics_dict(records: list[PredictionRecord], model: str) -> dict[str, Any]:
    import dataclasses

    return dataclasses.asdict(compute_metrics(records_to_case_results(records, model)))
