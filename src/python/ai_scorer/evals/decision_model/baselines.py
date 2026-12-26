from __future__ import annotations

import json
from typing import Any, Optional

from src.python.ai_scorer.evals.decision_model.extended_metrics import (
    PredictionRecord,
    compute_eval_metrics_dict,
    compute_extended_metrics,
)


def load_stored_reference(fixture_path: str) -> Optional[dict[str, Any]]:
    try:
        with open(fixture_path, "r", encoding="utf-8") as handle:
            raw = json.load(handle)
    except (OSError, json.JSONDecodeError):
        return None
    if not isinstance(raw, dict) or not isinstance(raw.get("meta"), dict):
        return None
    meta = raw["meta"]
    reference_run = meta.get("reference_run", {}) if isinstance(meta.get("reference_run"), dict) else {}
    return {
        "source": fixture_path,
        "fixture_model": meta.get("fixture_model", ""),
        "reference_metrics": meta.get("reference_metrics", {}),
        "reference_run": {
            "model": reference_run.get("model", ""),
            "profile": reference_run.get("profile", ""),
            "profile_version": reference_run.get("profile_version", ""),
            "pipeline_fingerprint": reference_run.get("pipeline_fingerprint", ""),
            "fixture_fingerprint": reference_run.get("fixture_fingerprint", ""),
            "metrics_fingerprint": reference_run.get("metrics_fingerprint", ""),
            "run_at": reference_run.get("run_at", ""),
        },
        "note": (
            "Stored local reference; only base EvalMetrics are present in "
            "meta.reference_metrics. Extended control metrics require "
            "--control-per-case."
        ),
    }


def _control_record(row: dict, model: str) -> PredictionRecord:
    candidate = row.get("candidate") if isinstance(row.get("candidate"), dict) else {}
    error = candidate.get("error")
    available = candidate.get("actual_score_available")
    score = candidate.get("actual_score")
    valid = error is None and available is not None
    if valid and available and (not isinstance(score, int) or score < 0 or score > 5):
        valid = False
    if valid and not available and score is not None:
        valid = False
    return PredictionRecord(
        case_id=str(row.get("case_id", "")),
        job_fingerprint=str(row.get("job_fingerprint", "")),
        fingerprint_basis=str(row.get("fingerprint_basis", "")),
        preference_key=str(row.get("preference_key", "")),
        expected_score=row.get("expected_score"),
        expected_score_available=row.get("expected_score_available"),
        predicted_score=score,
        predicted_available=available,
        distribution=None,
        valid=valid,
        error=error,
        invalid_reason=None if valid else "invalid_control_output",
        latency_ms=candidate.get("latency_ms", row.get("latency_ms")),
        input_basis=str(row.get("input_basis", "full_document")),
        tags=list(row.get("tags", []) or []),
    )


def load_control_per_case(path: str, model: str = "control") -> dict[str, Any]:
    with open(path, "r", encoding="utf-8") as handle:
        raw = json.load(handle)
    if not isinstance(raw, list):
        raise ValueError(f"Control per-case file must be a JSON array: {path}")
    records = [_control_record(row, model) for row in raw if isinstance(row, dict)]
    return {
        "source": path,
        "model": model,
        "records": records,
        "eval_metrics": compute_eval_metrics_dict(records, model),
        "extended_metrics": compute_extended_metrics(records),
    }


def load_generative_baseline(path: str) -> Optional[dict[str, Any]]:
    try:
        with open(path, "r", encoding="utf-8") as handle:
            raw = json.load(handle)
    except (OSError, json.JSONDecodeError):
        return None
    if not isinstance(raw, dict):
        return None
    return {
        "source": path,
        "candidate_model": raw.get("candidate_model", ""),
        "fixture_model": raw.get("fixture_model", ""),
        "run_at": raw.get("run_at", ""),
        "candidate_metrics": raw.get("candidate_metrics", {}),
        "golden_metrics": raw.get("golden_metrics", {}),
        "regression": raw.get("regression", {}),
        "note": (
            "Generative cloud baseline; fixture meta.fixture_model is "
            f"{raw.get('fixture_model', '(unknown)')!r}, so interpret Gemini-family "
            "results with that fixture provenance in mind."
        ),
    }


def compare_metrics(
    candidate: dict[str, Any],
    reference: dict[str, Any],
    metric_names: Optional[list[str]] = None,
) -> list[dict[str, Any]]:
    names = metric_names or [
        "exact_accuracy",
        "within_one_accuracy",
        "macro_f1",
        "na_f1",
        "mean_abs_error",
        "numeric_coverage",
        "invalid_output_rate",
        "p50_latency_ms",
        "p95_latency_ms",
    ]
    rows = []
    for name in names:
        if name not in candidate or name not in reference:
            continue
        candidate_value = candidate.get(name)
        reference_value = reference.get(name)
        if candidate_value is None or reference_value is None:
            continue
        delta = None
        if isinstance(candidate_value, (int, float)) and isinstance(reference_value, (int, float)):
            delta = candidate_value - reference_value
        rows.append(
            {
                "metric": name,
                "candidate": candidate_value,
                "reference": reference_value,
                "delta": delta,
            }
        )
    return rows
