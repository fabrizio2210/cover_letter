from __future__ import annotations

import datetime
import json
import os
from typing import Any

from src.python.ai_scorer.evals.decision_model.artifacts import (
    file_sha256,
    write_reports,
)
from src.python.ai_scorer.evals.decision_model.extended_metrics import (
    PredictionRecord,
    compute_eval_metrics_dict,
    compute_extended_metrics,
)
from src.python.ai_scorer.evals.decision_model.inputs import PreferenceCase, load_dataset
from src.python.ai_scorer.evals.decision_model.parsing import (
    decode_noul_score_distribution,
    validate_na_threshold,
)


def load_probability_rows(path: str) -> list[dict[str, Any]]:
    rows = []
    with open(path, "r", encoding="utf-8") as handle:
        for line_number, line in enumerate(handle, start=1):
            stripped = line.strip()
            if not stripped:
                continue
            try:
                row = json.loads(stripped)
            except json.JSONDecodeError as exc:
                raise ValueError(f"Invalid JSON at {path}:{line_number}: {exc}") from exc
            if isinstance(row, dict):
                rows.append(row)
    if not rows:
        raise ValueError(f"No probability rows found in {path}")
    return rows


def _load_probability_metadata(path: str) -> dict[str, Any]:
    meta_path = path + ".meta.json"
    try:
        with open(meta_path, "r", encoding="utf-8") as handle:
            data = json.load(handle)
        return data if isinstance(data, dict) else {}
    except (OSError, json.JSONDecodeError):
        return {}


def _case_lookup(cases: list[PreferenceCase]) -> dict[tuple[str, str], PreferenceCase]:
    lookup: dict[tuple[str, str], PreferenceCase] = {}
    for case in cases:
        key = (case.case_id, case.preference_key)
        if key in lookup:
            raise ValueError(
                f"Duplicate dataset case for key {key!r}"
            )
        lookup[key] = case
    return lookup


def records_from_probability_rows(
    rows: list[dict[str, Any]],
    cases: list[PreferenceCase],
    na_threshold: float = 0.5,
) -> list[PredictionRecord]:
    threshold = validate_na_threshold(na_threshold)
    lookup = _case_lookup(cases)
    records: list[PredictionRecord] = []
    for index, row in enumerate(rows):
        case_id = str(row.get("case_id", ""))
        preference_key = str(row.get("preference_key", ""))
        key = (case_id, preference_key)
        case = lookup.get(key)
        if case is None:
            raise ValueError(
                f"Probability row[{index}] key {key!r} has no matching dataset case"
            )
        distribution = row.get("probabilities")
        source_valid = row.get("valid", True) is not False and row.get("invalid_reason") is None
        predicted_label = None
        predicted_score = None
        predicted_available = None
        invalid_reason = None
        if not source_valid:
            invalid_reason = str(row.get("invalid_reason") or "invalid_source_row")
        elif not isinstance(distribution, dict):
            invalid_reason = "missing_probabilities"
        else:
            try:
                predicted_label, predicted_score, predicted_available = (
                    decode_noul_score_distribution(
                        distribution,
                        na_threshold=threshold,
                    )
                )
            except ValueError as exc:
                invalid_reason = f"invalid_probabilities: {exc}"
        records.append(
            PredictionRecord(
                case_id=case_id,
                job_fingerprint=str(row.get("job_fingerprint") or case.job_fingerprint),
                fingerprint_basis=str(
                    row.get("fingerprint_basis") or case.fingerprint_basis
                ),
                preference_key=preference_key,
                expected_score=case.expected_score,
                expected_score_available=case.expected_score_available,
                predicted_score=predicted_score,
                predicted_available=predicted_available,
                distribution=distribution if isinstance(distribution, dict) else None,
                valid=invalid_reason is None,
                error=None,
                invalid_reason=invalid_reason,
                latency_ms=row.get("latency_ms"),
                input_tokens=row.get("input_tokens"),
                output_tokens=row.get("output_tokens"),
                input_basis=str(row.get("input_basis") or case.input_basis),
                tags=list(case.tags),
                noul_confidence=row.get("noul_confidence"),
                score_mean=row.get("score_mean"),
                score_confidence=row.get("score_confidence"),
            )
        )
    return records


def _decoded_row(row: dict[str, Any], record: PredictionRecord, na_threshold: float) -> dict[str, Any]:
    updated = dict(row)
    updated["predicted_label"] = (
        "N/A"
        if record.predicted_available is False
        else (
            str(record.predicted_score)
            if record.predicted_score is not None
            else None
        )
    )
    updated["predicted_score"] = record.predicted_score
    updated["predicted_available"] = record.predicted_available
    updated["valid"] = record.valid
    updated["invalid_reason"] = record.invalid_reason or record.error
    updated["decoding_na_threshold"] = na_threshold
    return updated


def rescore_probabilities(
    probabilities_path: str,
    dataset_path: str,
    output_dir: str,
    na_threshold: float = 0.5,
) -> dict[str, Any]:
    threshold = validate_na_threshold(na_threshold)
    cases, _ = load_dataset(dataset_path, "auto")
    rows = load_probability_rows(probabilities_path)
    records = records_from_probability_rows(rows, cases, na_threshold=threshold)
    rescored_rows = [
        _decoded_row(row, record, threshold)
        for row, record in zip(rows, records)
    ]
    os.makedirs(output_dir, exist_ok=True)
    rescored_path = os.path.join(output_dir, "rescored_probabilities.jsonl")
    with open(rescored_path, "w", encoding="utf-8") as handle:
        for row in rescored_rows:
            handle.write(json.dumps(row, ensure_ascii=False) + "\n")

    extended_metrics = compute_extended_metrics(records)
    eval_metrics = compute_eval_metrics_dict(
        records,
        str(_load_probability_metadata(probabilities_path).get("model", "")),
    )
    run_at = datetime.datetime.now(datetime.timezone.utc).isoformat()
    sidecar = _load_probability_metadata(probabilities_path)
    first_row = rows[0] if rows else {}
    meta = dict(sidecar)
    for key in (
        "provider",
        "model",
        "question_formulation",
        "input_basis",
        "dataset_purpose",
        "prompt_metadata_sha256",
        "system_prompt_sha256",
    ):
        if not meta.get(key) and first_row.get(key) is not None:
            meta[key] = first_row.get(key)
    meta.update(
        {
            "run_at": run_at,
            "dataset_path": dataset_path,
            "dataset_sha256": file_sha256(dataset_path),
            "decoding": {
                "na_threshold": threshold,
                "numeric_decoding": "argmax",
            },
            "rescoring": {
                "source_probabilities": probabilities_path,
                "source_probabilities_sha256": file_sha256(probabilities_path),
                "rescored_at": run_at,
            },
        }
    )
    unique_jobs = len({record.job_fingerprint for record in records})
    stats = {
        "cases": len(records),
        "preferences": len(records),
        "unique_jobs": unique_jobs,
        "requests": unique_jobs,
        "observed_preferences_per_job": (
            len(records) / unique_jobs if unique_jobs else 0.0
        ),
    }
    report = {
        "status": "rescored",
        "meta": meta,
        "dataset": stats,
        "candidate": {
            "eval_metrics": eval_metrics,
            "extended_metrics": extended_metrics,
        },
        "baselines": {},
        "cost": {
            "pricing": meta.get("pricing", {}),
            "observed_preferences_per_job": stats["observed_preferences_per_job"],
            "cost_per_1000_jobs_observed": None,
            "target_preferences_per_job": meta.get("target_preferences_per_job"),
            "cost_per_1000_jobs_target": None,
            "warnings": ["Offline re-scoring makes no paid API calls; cost is unchanged."],
        },
        "notes": [
            f"Offline hierarchical re-score of {probabilities_path}",
            f"na_threshold={threshold}, numeric_decoding=argmax",
        ],
    }
    report_path, markdown_path = write_reports(output_dir, report)
    return {
        "records": records,
        "rows": rescored_rows,
        "report": report,
        "report_path": report_path,
        "markdown_path": markdown_path,
        "rescored_probabilities_path": rescored_path,
    }
