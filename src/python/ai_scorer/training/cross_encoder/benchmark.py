"""Benchmark the cross-encoder against the canonical golden fixtures.

Replicates the production evidence path (``retrieve_relevant_snippets``) to
build the same title + location + top-k snippet document the scorer sees, then
runs the cross-encoder instead of Ollama. Reports exact accuracy, within-one
accuracy, MAE, N/A F1 and per-case latency using the shared eval metrics.
"""
from __future__ import annotations

import argparse
import json
import os
import time
from dataclasses import asdict
from pathlib import Path

import torch

from src.python.ai_scorer.evals.metrics import CaseResult, compute_metrics
from src.python.ai_scorer.evals.schema import load_fixtures
from src.python.ai_scorer.training.cross_encoder import DEFAULT_MAX_LENGTH, NA_ID
from src.python.ai_scorer.training.cross_encoder.model import (
    CrossEncoderTwoHead,
    load_checkpoint,
    resolve_device,
)


def _retrieve_snippets(description: str, guidance: str, top_k: int) -> list[str]:
    try:
        from src.python.ai_scorer.ai_scorer import retrieve_relevant_snippets

        return retrieve_relevant_snippets(description, guidance, top_k=top_k)
    except Exception as exc:  # noqa: BLE001
        print(f"[cross-encoder] warn: snippet retrieval unavailable ({exc}); using empty context")
        return []


def build_document(title: str, location: str, snippets: list[str]) -> str:
    snippet_block = "\n".join(f"- {s}" for s in snippets)
    if not snippet_block:
        snippet_block = "- (no relevant snippets available)"
    return (
        f"Job Title: {title}\n"
        f"Job Location: {location}\n"
        "Relevant Context Snippets:\n"
        f"{snippet_block}\n"
    )


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Benchmark cross-encoder scorer on golden fixtures")
    parser.add_argument("--checkpoint", required=True, help="Path to a saved cross-encoder checkpoint")
    parser.add_argument("--fixtures", default="src/python/ai_scorer/evals/data/canonical/v1.json")
    parser.add_argument("--output-dir", default="eval-results/cross_encoder")
    parser.add_argument("--head-mode", choices=("single", "dual"), default="dual")
    parser.add_argument("--top-k", type=int, default=2)
    parser.add_argument("--max-length", type=int, default=DEFAULT_MAX_LENGTH)
    parser.add_argument("--batch-size", type=int, default=8)
    args = parser.parse_args(argv)

    device = resolve_device()
    if args.head_mode == "dual":
        model = CrossEncoderTwoHead.from_pretrained(args.checkpoint)
        tokenizer = model.tokenizer
        model.to(device)
        model.eval()
    else:
        model, tokenizer = load_checkpoint(args.checkpoint, device=device)

    cases = load_fixtures(args.fixtures)
    print(f"[cross-encoder] loaded {len(cases)} canonical cases from {args.fixtures}")

    results: list[CaseResult] = []
    queries: list[str] = []
    documents: list[str] = []
    case_refs: list = []

    for case in cases:
        snippets = _retrieve_snippets(case.description, case.preference_guidance, top_k=args.top_k)
        queries.append(case.preference_guidance)
        documents.append(build_document(case.title, case.location, snippets))
        case_refs.append(case)

    # Batch prediction with per-case timing measured on the full end-to-end loop.
    batch_size = args.batch_size
    for start_idx in range(0, len(cases), batch_size):
        batch_cases = case_refs[start_idx : start_idx + batch_size]
        batch_queries = queries[start_idx : start_idx + batch_size]
        batch_documents = documents[start_idx : start_idx + batch_size]

        t0 = time.perf_counter()
        with torch.no_grad():
            encoded = tokenizer(
                batch_queries,
                batch_documents,
                max_length=args.max_length,
                padding=True,
                truncation="only_second",
                return_tensors="pt",
            )
            encoded = {k: v.to(device) for k, v in encoded.items()}
            if args.head_mode == "dual":
                score_logits, availability_logits = model(**encoded)
                score_ids = score_logits.argmax(dim=-1).tolist()
                availability_ids = availability_logits.argmax(dim=-1).tolist()
                pred_ids = [NA_ID if avail == 1 else score for score, avail in zip(score_ids, availability_ids)]
            else:
                logits = model(**encoded).logits
                pred_ids = logits.argmax(dim=-1).tolist()
        elapsed_ms = (time.perf_counter() - t0) * 1000.0
        per_case_ms = elapsed_ms / len(batch_cases)

        for case, pred_id in zip(batch_cases, pred_ids):
            if pred_id == NA_ID:
                actual_score = None
                actual_available = False
            else:
                actual_score = pred_id
                actual_available = True
            results.append(
                CaseResult(
                    case_id=case.case_id,
                    model="cross-encoder",
                    expected_score=case.expected_score,
                    expected_score_available=case.expected_score_available,
                    actual_score=actual_score,
                    actual_score_available=actual_available,
                    error=None,
                    latency_ms=per_case_ms,
                )
            )

    metrics = compute_metrics(results)

    # Within-one accuracy over numeric pairs.
    within_one = 0
    within_one_count = 0
    for r in results:
        if (
            r.error is None
            and r.expected_score_available
            and r.actual_score_available
            and r.expected_score is not None
            and r.actual_score is not None
        ):
            within_one_count += 1
            if abs(r.expected_score - r.actual_score) <= 1:
                within_one += 1

    report = {
        "checkpoint": args.checkpoint,
        "fixtures": args.fixtures,
        "case_count": len(cases),
        "exact_accuracy": metrics.exact_accuracy,
        "within_one_accuracy": within_one / within_one_count if within_one_count else 0.0,
        "mean_abs_error": metrics.mean_abs_error,
        "na": {
            "precision": metrics.na_precision,
            "recall": metrics.na_recall,
            "f1": metrics.na_f1,
        },
        "score_distribution": metrics.score_distribution,
        "latency": {
            "mean_ms": metrics.mean_latency_ms,
            "p50_ms": metrics.p50_latency_ms,
            "p95_ms": metrics.p95_latency_ms,
        },
        "per_case": [asdict(r) for r in results],
    }

    os.makedirs(args.output_dir, exist_ok=True)
    report_path = Path(args.output_dir) / "benchmark.json"
    report_path.write_text(json.dumps(report, indent=2, ensure_ascii=False), encoding="utf-8")

    print(f"[cross-encoder] exact_accuracy={metrics.exact_accuracy:.3f}")
    print(f"[cross-encoder] within_one_accuracy={report['within_one_accuracy']:.3f}")
    print(f"[cross-encoder] mean_abs_error={metrics.mean_abs_error:.3f}")
    print(f"[cross-encoder] na_f1={metrics.na_f1:.3f}")
    if metrics.mean_latency_ms is not None:
        print(
            f"[cross-encoder] latency mean={metrics.mean_latency_ms:.1f}ms "
            f"p50={metrics.p50_latency_ms:.1f}ms p95={metrics.p95_latency_ms:.1f}ms"
        )
    print(f"[cross-encoder] report={report_path}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
