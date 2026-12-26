from __future__ import annotations

import hashlib
import json
import os
from pathlib import Path
from typing import Any

from src.python.ai_scorer.evals.decision_model.extended_metrics import PredictionRecord
from src.python.ai_scorer.evals.decision_model.inputs import PreferenceCase

DATASET_PURPOSE_CANONICAL = "canonical_eval"
DATASET_PURPOSE_DISTILLATION = "distillation"
SUPPORTED_DATASET_PURPOSES = {DATASET_PURPOSE_CANONICAL, DATASET_PURPOSE_DISTILLATION}

REPO_ROOT = Path(__file__).resolve().parents[5]
DEFAULT_CANONICAL_FIXTURE = (
    REPO_ROOT / "src/python/ai_scorer/evals/data/canonical/v1.json"
)
DEFAULT_SPLIT_MANIFEST = (
    REPO_ROOT / "src/python/ai_scorer/training/data/export/split-manifest.json"
)


def file_sha256(path: str) -> str:
    digest = hashlib.sha256()
    with open(path, "rb") as handle:
        for chunk in iter(lambda: handle.read(65536), b""):
            digest.update(chunk)
    return digest.hexdigest()


def load_promotion_exclusion_fingerprints(
    canonical_path: str = str(DEFAULT_CANONICAL_FIXTURE),
    manifest_path: str = str(DEFAULT_SPLIT_MANIFEST),
) -> set[str]:
    fingerprints: set[str] = set()
    try:
        with open(manifest_path, "r", encoding="utf-8") as handle:
            manifest = json.load(handle)
        if isinstance(manifest, dict):
            for key in (
                "golden_fingerprints",
                "confirmed_promotion_fingerprints",
                "quarantined_fingerprints",
                "promotion_exclusion_fingerprints",
            ):
                for value in manifest.get(key, []) or []:
                    fingerprints.add(str(value))
    except (OSError, json.JSONDecodeError):
        pass
    try:
        with open(canonical_path, "r", encoding="utf-8") as handle:
            raw = json.load(handle)
        cases = raw.get("cases", []) if isinstance(raw, dict) else raw
        if isinstance(cases, list):
            for case in cases:
                if isinstance(case, dict) and case.get("job_fingerprint"):
                    fingerprints.add(str(case["job_fingerprint"]))
    except (OSError, json.JSONDecodeError):
        pass
    return fingerprints


def validate_dataset_purpose(
    purpose: str,
    dataset_path: str,
    cases: list[PreferenceCase],
    *,
    canonical_path: str = str(DEFAULT_CANONICAL_FIXTURE),
    manifest_path: str = str(DEFAULT_SPLIT_MANIFEST),
) -> dict[str, Any]:
    if purpose not in SUPPORTED_DATASET_PURPOSES:
        raise ValueError(f"Unsupported dataset purpose: {purpose}")
    excluded = load_promotion_exclusion_fingerprints(canonical_path, manifest_path)
    case_fingerprints = {case.job_fingerprint for case in cases}
    if purpose == DATASET_PURPOSE_DISTILLATION:
        resolved_dataset = Path(dataset_path).resolve()
        resolved_canonical = Path(canonical_path).resolve()
        if resolved_dataset == resolved_canonical:
            raise ValueError(
                "Refusing distillation export from the canonical promotion fixture; "
                "canonical probabilities are for error analysis and calibration only"
            )
        try:
            if file_sha256(dataset_path) == file_sha256(canonical_path):
                raise ValueError(
                    "Refusing distillation export: dataset content matches the canonical "
                    "promotion fixture"
                )
        except OSError:
            pass
        overlap = sorted(case_fingerprints & excluded)
        if overlap:
            preview = ", ".join(overlap[:5])
            raise ValueError(
                "Refusing distillation export: dataset contains "
                f"{len(overlap)} promotion-exclusion fingerprint(s): {preview}"
            )
    return {
        "dataset_purpose": purpose,
        "canonical_fixture": str(canonical_path),
        "promotion_exclusion_fingerprint_count": len(excluded),
        "promotion_isolation": (
            "canonical probabilities are error-analysis/calibration only"
            if purpose == DATASET_PURPOSE_CANONICAL
            else "leakage-free distillation export verified against promotion exclusions"
        ),
    }


def probability_row(record: PredictionRecord, metadata: dict[str, Any]) -> dict[str, Any]:
    predicted_label = (
        "N/A"
        if record.predicted_available is False
        else (str(record.predicted_score) if record.predicted_score is not None else None)
    )
    return {
        "case_id": record.case_id,
        "job_fingerprint": record.job_fingerprint,
        "fingerprint_basis": record.fingerprint_basis,
        "preference_key": record.preference_key,
        "predicted_label": predicted_label,
        "predicted_score": record.predicted_score,
        "predicted_available": record.predicted_available,
        "probabilities": record.distribution,
        "valid": record.valid,
        "invalid_reason": record.invalid_reason or record.error,
        "latency_ms": record.latency_ms,
        "input_tokens": record.input_tokens,
        "output_tokens": record.output_tokens,
        "noul_confidence": record.noul_confidence,
        "score_mean": record.score_mean,
        "score_confidence": record.score_confidence,
        "dataset_sha256": metadata.get("dataset_sha256"),
        "model": metadata.get("model"),
        "provider": metadata.get("provider"),
        "question_formulation": metadata.get("question_formulation"),
        "input_basis": metadata.get("input_basis", record.input_basis),
        "dataset_purpose": metadata.get("dataset_purpose"),
        "prompt_metadata_sha256": metadata.get("prompt_metadata_sha256"),
        "system_prompt_sha256": metadata.get("system_prompt_sha256"),
    }


def write_probabilities_jsonl(
    path: str,
    records: list[PredictionRecord],
    metadata: dict[str, Any],
) -> tuple[str, str]:
    os.makedirs(os.path.dirname(os.path.abspath(path)), exist_ok=True)
    meta_path = path + ".meta.json"
    if os.path.exists(meta_path):
        try:
            with open(meta_path, "r", encoding="utf-8") as existing_handle:
                existing = json.load(existing_handle)
            existing_purpose = existing.get("dataset_purpose")
            new_purpose = metadata.get("dataset_purpose")
            if existing_purpose and new_purpose and existing_purpose != new_purpose:
                raise ValueError(
                    "Refusing to mix probability exports: existing artifact has "
                    f"dataset_purpose={existing_purpose!r}, new export is {new_purpose!r}"
                )
        except (OSError, json.JSONDecodeError):
            pass
    with open(path, "w", encoding="utf-8") as handle:
        for record in records:
            handle.write(json.dumps(probability_row(record, metadata), ensure_ascii=False) + "\n")
    with open(meta_path, "w", encoding="utf-8") as handle:
        json.dump(metadata, handle, indent=2, ensure_ascii=False)
        handle.write("\n")
    return path, meta_path


def _fmt(value: Any, digits: int = 3) -> str:
    if value is None:
        return "n/a"
    if isinstance(value, float):
        return f"{value:.{digits}f}"
    return str(value)


def render_markdown_report(report: dict[str, Any]) -> str:
    candidate = report.get("candidate", {})
    extended = candidate.get("extended_metrics", {})
    eval_metrics = candidate.get("eval_metrics", {})
    stats = report.get("dataset", {})
    meta = report.get("meta", {})
    lines = [
        "# Decision Model Benchmark Report",
        "",
        f"- Status: {report.get('status', 'completed')}",
        f"- Provider / model: {meta.get('provider')} / {meta.get('model')}",
        f"- Question formulation: {meta.get('question_formulation')}",
        f"- Input basis: {meta.get('input_basis')}",
        f"- Dataset purpose: {meta.get('dataset_purpose')}",
        f"- Dataset: `{meta.get('dataset_path')}` (sha256 `{meta.get('dataset_sha256')}`)",
        f"- Cases / preferences: {stats.get('cases')} across {stats.get('unique_jobs')} unique jobs",
        f"- Requests: {stats.get('requests')}",
        f"- Prompt metadata hash: `{meta.get('prompt_metadata_sha256')}`",
        *(
            [
                f"- Decoding: na_threshold={meta['decoding'].get('na_threshold')} "
                f"(numeric={meta['decoding'].get('numeric_decoding')})"
            ]
            if isinstance(meta.get("decoding"), dict)
            else []
        ),
        "",
        "## Candidate metrics",
        "",
        "| Metric | Value |",
        "| --- | ---: |",
        f"| Exact accuracy | {_fmt(extended.get('exact_accuracy'))} |",
        f"| Within-one accuracy | {_fmt(extended.get('within_one_accuracy'))} |",
        f"| Macro-F1 (support > 0) | {_fmt(extended.get('macro_f1'))} |",
        f"| N/A F1 | {_fmt(extended.get('na_f1'))} |",
        f"| MAE | {_fmt(extended.get('mean_abs_error'))} |",
        f"| Numeric coverage | {_fmt(extended.get('numeric_coverage'))} |",
        f"| Invalid-output rate | {_fmt(extended.get('invalid_output_rate'))} |",
        f"| P50 latency (ms) | {_fmt(extended.get('p50_latency_ms'), 1)} |",
        f"| P95 latency (ms) | {_fmt(extended.get('p95_latency_ms'), 1)} |",
        f"| Legacy exact_accuracy | {_fmt(eval_metrics.get('exact_accuracy'))} |",
        f"| Legacy na_f1 | {_fmt(eval_metrics.get('na_f1'))} |",
        "",
        f"Class support note: {extended.get('class_support_note', '')}",
        "",
        "## Per-class F1",
        "",
        "| Class | Support | Precision | Recall | F1 |",
        "| --- | ---: | ---: | ---: | ---: |",
    ]
    for label, values in extended.get("per_class_f1", {}).items():
        lines.append(
            f"| {label} | {values.get('support')} | {_fmt(values.get('precision'))} | "
            f"{_fmt(values.get('recall'))} | {_fmt(values.get('f1'))} |"
        )
    lines.extend(["", "## Baselines", ""])
    baselines = report.get("baselines", {})
    stored = baselines.get("stored_local_reference")
    if stored:
        model = stored.get("reference_run", {}).get("model") or "(unknown)"
        lines.append(
            f"- Stored local reference: `{model}` "
            f"(fixture_model={stored.get('fixture_model')!r})"
        )
        for row in stored.get("comparison", []):
            lines.append(
                f"  - {row['metric']}: candidate={_fmt(row['candidate'])} "
                f"reference={_fmt(row['reference'])} delta={_fmt(row['delta'])}"
            )
    control = baselines.get("control_per_case")
    if control:
        ce = control.get("extended_metrics", {})
        lines.append(
            f"- Control per-case (`{control.get('source')}`): exact={_fmt(ce.get('exact_accuracy'))}, "
            f"macro_f1={_fmt(ce.get('macro_f1'))}, na_f1={_fmt(ce.get('na_f1'))}, "
            f"mae={_fmt(ce.get('mean_abs_error'))}, coverage={_fmt(ce.get('numeric_coverage'))}"
        )
    generative = baselines.get("generative_cloud_baseline")
    if generative:
        cm = generative.get("candidate_metrics", {})
        lines.append(
            f"- Generative cloud baseline (`{generative.get('source')}`, "
            f"model={generative.get('candidate_model')}): "
            f"exact={_fmt(cm.get('exact_accuracy'))}, na_f1={_fmt(cm.get('na_f1'))}, "
            f"mae={_fmt(cm.get('mean_abs_error'))}"
        )
        lines.append(f"  - Note: {generative.get('note')}")
    cost = report.get("cost", {})
    lines.extend(
        [
            "",
            "## Cost",
            "",
            f"- Observed preferences/job: {_fmt(cost.get('observed_preferences_per_job'), 2)}",
            f"- USD per 1,000 jobs (observed): {_fmt(cost.get('cost_per_1000_jobs_observed'), 4)}",
            f"- Target preferences/job: {_fmt(cost.get('target_preferences_per_job'), 2)}",
            f"- USD per 1,000 jobs (target): {_fmt(cost.get('cost_per_1000_jobs_target'), 4)}",
        ]
    )
    for warning in cost.get("warnings", []):
        lines.append(f"- Warning: {warning}")
    lines.extend(
        [
            "",
            "## Notes",
            "",
            "- Class `1` historically has zero golden support in `canonical/v1.json`; "
            "macro-F1 is reported over classes with support > 0.",
            "- Latency is measured per batched job request and attributed to each preference "
            "in that batch.",
            "- Canonical probability exports are for error analysis and calibration only and "
            "must not be used for distillation or training.",
            "",
        ]
    )
    return "\n".join(lines)


def write_reports(output_dir: str, report: dict[str, Any]) -> tuple[str, str]:
    os.makedirs(output_dir, exist_ok=True)
    report_path = os.path.join(output_dir, "report.json")
    markdown_path = os.path.join(output_dir, "report.md")
    with open(report_path, "w", encoding="utf-8") as handle:
        json.dump(report, handle, indent=2, ensure_ascii=False)
        handle.write("\n")
    with open(markdown_path, "w", encoding="utf-8") as handle:
        handle.write(render_markdown_report(report))
    return report_path, markdown_path
