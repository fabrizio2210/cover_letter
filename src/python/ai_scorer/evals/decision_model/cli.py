from __future__ import annotations

import argparse
import datetime
import os
import sys
from typing import Any, Optional

from src.python.ai_scorer.evals.decision_model.artifacts import (
    DATASET_PURPOSE_CANONICAL,
    DATASET_PURPOSE_DISTILLATION,
    DEFAULT_CANONICAL_FIXTURE,
    DEFAULT_SPLIT_MANIFEST,
    SUPPORTED_DATASET_PURPOSES,
    file_sha256,
    validate_dataset_purpose,
    write_probabilities_jsonl,
    write_reports,
)
from src.python.ai_scorer.evals.decision_model.baselines import (
    compare_metrics,
    load_control_per_case,
    load_generative_baseline,
    load_stored_reference,
)
from src.python.ai_scorer.evals.decision_model.cost import Pricing, build_cost_report
from src.python.ai_scorer.evals.decision_model.extended_metrics import (
    PredictionRecord,
    compute_eval_metrics_dict,
    compute_extended_metrics,
)
from src.python.ai_scorer.evals.decision_model.inputs import (
    chunk_batches,
    dataset_statistics,
    group_cases_by_job,
    load_dataset,
)
from src.python.ai_scorer.evals.decision_model.parsing import (
    parse_decisions_response,
    validate_na_threshold,
)
from src.python.ai_scorer.evals.decision_model.prompts import prompt_metadata
from src.python.ai_scorer.evals.decision_model.providers import (
    MissingCredentialsError,
    ProviderError,
    build_provider,
)
from src.python.ai_scorer.evals.decision_model.rescore import rescore_probabilities


def _percentile(values: list[float], p: float) -> float:
    ordered = sorted(values)
    k = (len(ordered) - 1) * p / 100.0
    low = int(k)
    high = min(low + 1, len(ordered) - 1)
    return ordered[low] + (ordered[high] - ordered[low]) * (k - low)


def _request_latency_stats(request_rows: list[dict]) -> dict[str, Optional[float]]:
    latencies = [
        row["latency_ms"]
        for row in request_rows
        if row.get("latency_ms") is not None and row.get("error") is None
    ]
    if not latencies:
        return {"mean_ms": None, "p50_ms": None, "p95_ms": None, "total_ms": None}
    return {
        "mean_ms": sum(latencies) / len(latencies),
        "p50_ms": _percentile(latencies, 50),
        "p95_ms": _percentile(latencies, 95),
        "total_ms": sum(latencies),
    }


def _base_meta(args: argparse.Namespace, input_basis: str) -> dict[str, Any]:
    meta = {
        "run_at": datetime.datetime.now(datetime.timezone.utc).isoformat(),
        "provider": args.provider,
        "model": args.model,
        "question_formulation": "noul+score",
        "input_basis": input_basis,
        "dataset_path": args.dataset,
        "dataset_purpose": args.dataset_purpose,
        "batching": {
            "max_preferences_per_request": args.max_preferences_per_request,
        },
        "pricing": Pricing(
            input_usd_per_1m=args.pricing_input_per_1m,
            output_usd_per_1m=args.pricing_output_per_1m,
            usd_per_request=args.pricing_per_request,
        ).to_dict(),
        "target_preferences_per_job": args.target_preferences_per_job,
        "decoding": {
            "na_threshold": args.na_threshold,
            "numeric_decoding": "argmax",
        },
    }
    meta.update(prompt_metadata(input_basis))
    return meta


def _load_baselines(
    args: argparse.Namespace,
    candidate_extended: Optional[dict[str, Any]],
) -> dict[str, Any]:
    baselines: dict[str, Any] = {}
    if args.reference_fixture:
        stored = load_stored_reference(args.reference_fixture)
        if stored is not None:
            if candidate_extended is not None:
                stored["comparison"] = compare_metrics(
                    candidate_extended,
                    stored.get("reference_metrics", {}),
                )
            baselines["stored_local_reference"] = stored
            baselines["stored_local_reference"]["fixture_model_note"] = (
                "canonical/v1.json meta.fixture_model is "
                f"{stored.get('fixture_model')!r}; interpret Gemini-family baselines "
                "with that fixture provenance."
            )
    if args.control_per_case:
        control = load_control_per_case(args.control_per_case, model=args.control_model)
        control.pop("records", None)
        if candidate_extended is not None:
            control["comparison"] = compare_metrics(
                candidate_extended,
                control.get("extended_metrics", {}),
            )
        baselines["control_per_case"] = control
    if args.generative_baseline:
        generative = load_generative_baseline(args.generative_baseline)
        if generative is not None:
            if candidate_extended is not None:
                generative["comparison"] = compare_metrics(
                    candidate_extended,
                    generative.get("candidate_metrics", {}),
                )
            baselines["generative_cloud_baseline"] = generative
    return baselines


def _run_benchmark(args: argparse.Namespace) -> int:
    try:
        cases, input_basis = load_dataset(args.dataset, args.input_basis)
    except (OSError, ValueError) as exc:
        print(f"[decision-model] ERROR: failed to load dataset: {exc}")
        return 2

    try:
        isolation = validate_dataset_purpose(
            args.dataset_purpose,
            args.dataset,
            cases,
            canonical_path=args.canonical_fixture,
            manifest_path=args.promotion_manifest,
        )
    except ValueError as exc:
        print(f"[decision-model] ERROR: {exc}")
        return 2

    batches = chunk_batches(
        group_cases_by_job(cases),
        max_preferences=args.max_preferences_per_request,
    )
    stats = dataset_statistics(cases, batches)
    meta = _base_meta(args, input_basis)
    meta["dataset_sha256"] = file_sha256(args.dataset)
    meta["promotion_isolation"] = isolation

    pricing = Pricing(
        input_usd_per_1m=args.pricing_input_per_1m,
        output_usd_per_1m=args.pricing_output_per_1m,
        usd_per_request=args.pricing_per_request,
    )

    try:
        provider = build_provider(
            args.provider,
            args.model,
            base_url=args.base_url or None,
            decisions_path=args.decisions_path or None,
            timeout=args.timeout,
        )
    except ValueError as exc:
        print(f"[decision-model] ERROR: {exc}")
        return 2

    if args.dry_run:
        planned_requests = []
        for index, batch in enumerate(batches, start=1):
            request_body = provider.build_request(batch)
            questions = request_body.get("questions", {})
            type_counts: dict[str, int] = {}
            for question in questions.values():
                question_type = str(question.get("type", ""))
                type_counts[question_type] = type_counts.get(question_type, 0) + 1
            planned_requests.append(
                {
                    "request_id": f"req-{index:04d}",
                    "job_fingerprint": batch.job_fingerprint,
                    "preferences": [case.preference_key for case in batch.preferences],
                    "question_count": len(questions),
                    "question_types": type_counts,
                    "request_chars": len(str(request_body)),
                }
            )
        cost_report = build_cost_report(
            pricing,
            input_tokens=None,
            output_tokens=None,
            requests=len(batches),
            jobs=stats["unique_jobs"],
            preferences=len(cases),
            target_preferences_per_job=args.target_preferences_per_job,
        )
        report = {
            "status": "dry_run",
            "meta": meta,
            "dataset": stats,
            "planned_requests": planned_requests,
            "baselines": _load_baselines(args, None),
            "cost": cost_report,
            "notes": [
                "Dry run made no network calls and did not require credentials."
            ],
        }
        report_path, markdown_path = write_reports(args.output_dir, report)
        print(
            f"[decision-model] DRY RUN: {len(cases)} cases grouped into "
            f"{len(batches)} job requests ({stats['unique_jobs']} unique jobs)"
        )
        print(f"[decision-model] Report written: {report_path}")
        print(f"[decision-model] Summary written: {markdown_path}")
        return 0

    if not args.allow_paid_calls:
        print(
            "[decision-model] ERROR: live paid API calls require --allow-paid-calls "
            "(use --dry-run to inspect the planned requests without credentials)"
        )
        return 2
    try:
        provider.resolve_api_key()
    except MissingCredentialsError as exc:
        print(f"[decision-model] ERROR: {exc}")
        return 2

    print(
        f"[decision-model] Running {args.provider}/{args.model} on {len(cases)} cases "
        f"in {len(batches)} batched job requests ({input_basis}, noul+score)"
    )

    records: list[PredictionRecord] = []
    request_rows: list[dict[str, Any]] = []

    for index, batch in enumerate(batches, start=1):
        request_id = f"req-{index:04d}"
        request_row: dict[str, Any] = {
            "request_id": request_id,
            "job_fingerprint": batch.job_fingerprint,
            "preferences": [case.preference_key for case in batch.preferences],
            "latency_ms": None,
            "input_tokens": None,
            "output_tokens": None,
            "error": None,
        }
        try:
            response = provider.score_batch(batch)
        except ProviderError as exc:
            request_row["error"] = str(exc)
            request_rows.append(request_row)
            for case in batch.preferences:
                records.append(
                    PredictionRecord(
                        case_id=case.case_id,
                        job_fingerprint=case.job_fingerprint,
                        fingerprint_basis=case.fingerprint_basis,
                        preference_key=case.preference_key,
                        expected_score=case.expected_score,
                        expected_score_available=case.expected_score_available,
                        predicted_score=None,
                        predicted_available=None,
                        distribution=None,
                        valid=False,
                        error=str(exc),
                        latency_ms=None,
                        input_basis=case.input_basis,
                        tags=case.tags,
                    )
                )
            if args.verbose:
                print(f"[decision-model] {request_id} ERROR: {exc}")
            continue

        parsed = parse_decisions_response(
            response.payload,
            response.question_map,
            na_threshold=args.na_threshold,
        )
        preference_count = len(batch.preferences)
        request_row["latency_ms"] = response.latency_ms
        request_row["input_tokens"] = response.usage.input_tokens
        request_row["output_tokens"] = response.usage.output_tokens
        input_share = (
            response.usage.input_tokens / preference_count
            if response.usage.input_tokens is not None and preference_count
            else None
        )
        output_share = (
            response.usage.output_tokens / preference_count
            if response.usage.output_tokens is not None and preference_count
            else None
        )
        invalid_reasons = []
        for case in batch.preferences:
            prediction = parsed[case.case_id]
            if not prediction.valid:
                invalid_reasons.append(f"{case.preference_key}:{prediction.invalid_reason}")
            records.append(
                PredictionRecord(
                    case_id=case.case_id,
                    job_fingerprint=case.job_fingerprint,
                    fingerprint_basis=case.fingerprint_basis,
                    preference_key=case.preference_key,
                    expected_score=case.expected_score,
                    expected_score_available=case.expected_score_available,
                    predicted_score=prediction.score,
                    predicted_available=prediction.score_available,
                    distribution=prediction.distribution,
                    valid=prediction.valid,
                    error=None,
                    invalid_reason=prediction.invalid_reason,
                    latency_ms=response.latency_ms,
                    input_tokens=input_share,
                    output_tokens=output_share,
                    input_basis=case.input_basis,
                    tags=case.tags,
                    noul_confidence=prediction.noul_confidence,
                    score_mean=prediction.score_mean,
                    score_confidence=prediction.score_confidence,
                )
            )
        if invalid_reasons:
            request_row["invalid_reasons"] = invalid_reasons
        request_rows.append(request_row)
        if args.verbose:
            print(
                f"[decision-model] {request_id} job={batch.job_fingerprint[:18]}... "
                f"prefs={preference_count} latency={response.latency_ms:.1f}ms"
            )

    extended_metrics = compute_extended_metrics(records)
    eval_metrics = compute_eval_metrics_dict(records, args.model)
    request_latency = _request_latency_stats(request_rows)

    cost_report = build_cost_report(
        pricing,
        input_tokens=extended_metrics.get("input_tokens"),
        output_tokens=extended_metrics.get("output_tokens"),
        requests=len(batches),
        jobs=stats["unique_jobs"],
        preferences=len(cases),
        target_preferences_per_job=args.target_preferences_per_job,
    )
    baselines = _load_baselines(args, extended_metrics)

    report = {
        "status": "completed",
        "meta": meta,
        "dataset": stats,
        "candidate": {
            "eval_metrics": eval_metrics,
            "extended_metrics": extended_metrics,
            "request_latency": request_latency,
            "requests": request_rows,
        },
        "baselines": baselines,
        "cost": cost_report,
        "notes": [
            "Class `1` has zero golden support in canonical/v1.json; macro-F1 uses "
            "classes with support > 0.",
            "Latency is measured per batched job request and attributed to each "
            "preference in that batch.",
            "Canonical probability exports are for error analysis and calibration only "
            "and must not be used for distillation or training.",
        ],
    }
    report_path, markdown_path = write_reports(args.output_dir, report)
    print(f"[decision-model] Report written: {report_path}")
    print(f"[decision-model] Summary written: {markdown_path}")

    if args.export_probabilities:
        probabilities_path = os.path.join(args.output_dir, "probabilities.jsonl")
        prob_path, meta_path = write_probabilities_jsonl(
            probabilities_path,
            records,
            {**meta},
        )
        print(f"[decision-model] Probabilities written: {prob_path}")
        print(f"[decision-model] Probability metadata: {meta_path}")

    print(
        "[decision-model] Candidate: "
        f"exact={extended_metrics['exact_accuracy']:.3f} "
        f"within_one={extended_metrics['within_one_accuracy']:.3f} "
        f"macro_f1={extended_metrics['macro_f1']:.3f} "
        f"na_f1={extended_metrics['na_f1']:.3f} "
        f"mae={extended_metrics['mean_abs_error']:.3f} "
        f"coverage={extended_metrics['numeric_coverage']:.3f} "
        f"invalid={extended_metrics['invalid_output_rate']:.3f}"
    )
    return 0 if extended_metrics["errored"] == 0 else 1


def _cmd_rescore(args: argparse.Namespace) -> int:
    try:
        result = rescore_probabilities(
            args.probabilities,
            args.dataset,
            args.output_dir,
            na_threshold=args.na_threshold,
        )
    except (OSError, ValueError) as exc:
        print(f"[decision-model] ERROR: {exc}")
        return 2
    metrics = result["report"]["candidate"]["extended_metrics"]
    print(f"[decision-model] Rescored probabilities: {result['rescored_probabilities_path']}")
    print(f"[decision-model] Report written: {result['report_path']}")
    print(f"[decision-model] Summary written: {result['markdown_path']}")
    print(
        "[decision-model] Rescored candidate: "
        f"exact={metrics['exact_accuracy']:.3f} "
        f"within_one={metrics['within_one_accuracy']:.3f} "
        f"macro_f1={metrics['macro_f1']:.3f} "
        f"na_f1={metrics['na_f1']:.3f} "
        f"mae={metrics['mean_abs_error']:.3f} "
        f"coverage={metrics['numeric_coverage']:.3f}"
    )
    return 0


def _probability_threshold(value: str) -> float:
    try:
        return validate_na_threshold(float(value))
    except (TypeError, ValueError) as exc:
        raise argparse.ArgumentTypeError(str(exc)) from exc


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="python -m src.python.ai_scorer.evals.decision_model.cli",
        description="Decision Model API scorer ceiling and soft-label benchmark",
    )
    sub = parser.add_subparsers(dest="cmd", required=True)
    benchmark = sub.add_parser(
        "benchmark",
        help="Run the Decision Model benchmark against an evaluation dataset",
    )
    benchmark.add_argument(
        "--provider",
        default="gemini-decision",
        help="Decision Model provider (default: gemini-decision)",
    )
    benchmark.add_argument(
        "--model",
        default=os.environ.get("GEMINI_DECISION_MODEL", "gemini-decision-2"),
    )
    benchmark.add_argument(
        "--base-url",
        default=os.environ.get("GEMINI_DECISION_BASE_URL", ""),
    )
    benchmark.add_argument(
        "--decisions-path",
        default=os.environ.get("GEMINI_DECISIONS_PATH", ""),
    )
    benchmark.add_argument(
        "--dataset",
        default=str(DEFAULT_CANONICAL_FIXTURE),
        help="Fixture JSON or JSONL dataset (canonical, candidate, or training export)",
    )
    benchmark.add_argument(
        "--input-basis",
        choices=["auto", "full_document", "snippets"],
        default="auto",
        help="full_document uses job description; snippets mirrors production snippet prompts",
    )
    benchmark.add_argument(
        "--output-dir",
        default="eval-results/decision-model",
    )
    benchmark.add_argument(
        "--dataset-purpose",
        choices=[DATASET_PURPOSE_CANONICAL, DATASET_PURPOSE_DISTILLATION],
        default=DATASET_PURPOSE_CANONICAL,
    )
    benchmark.add_argument("--canonical-fixture", default=str(DEFAULT_CANONICAL_FIXTURE))
    benchmark.add_argument(
        "--promotion-manifest",
        default=str(DEFAULT_SPLIT_MANIFEST),
    )
    benchmark.add_argument("--reference-fixture", default=str(DEFAULT_CANONICAL_FIXTURE))
    benchmark.add_argument("--control-per-case", default="")
    benchmark.add_argument("--control-model", default="control")
    benchmark.add_argument("--generative-baseline", default="")
    benchmark.add_argument("--pricing-input-per-1m", type=float, default=None)
    benchmark.add_argument("--pricing-output-per-1m", type=float, default=None)
    benchmark.add_argument("--pricing-per-request", type=float, default=None)
    benchmark.add_argument("--target-preferences-per-job", type=float, default=10.0)
    benchmark.add_argument("--max-preferences-per-request", type=int, default=0)
    benchmark.add_argument("--timeout", type=float, default=60.0)
    benchmark.add_argument(
        "--export-probabilities",
        action=argparse.BooleanOptionalAction,
        default=True,
    )
    benchmark.add_argument("--allow-paid-calls", action="store_true")
    benchmark.add_argument("--dry-run", action="store_true")
    benchmark.add_argument("--verbose", "-v", action="store_true")
    benchmark.add_argument(
        "--na-threshold",
        type=_probability_threshold,
        default=0.5,
        help="Hierarchical N/A gate threshold; p(na) >= threshold decodes as N/A",
    )
    rescore = sub.add_parser(
        "rescore",
        help="Offline re-decode saved probabilities.jsonl and recompute metrics",
    )
    rescore.add_argument("--probabilities", required=True)
    rescore.add_argument("--dataset", default=str(DEFAULT_CANONICAL_FIXTURE))
    rescore.add_argument("--output-dir", default="eval-results/decision-model-rescored")
    rescore.add_argument(
        "--na-threshold",
        type=_probability_threshold,
        default=0.5,
    )
    return parser


def main(argv: Optional[list[str]] = None) -> int:
    parser = build_parser()
    args = parser.parse_args(argv)
    if args.cmd == "benchmark":
        return _run_benchmark(args)
    if args.cmd == "rescore":
        return _cmd_rescore(args)
    parser.error(f"Unknown command: {args.cmd}")
    return 2


if __name__ == "__main__":
    sys.exit(main())
