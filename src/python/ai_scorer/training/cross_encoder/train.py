"""Fine-tuning entrypoint for the cross-encoder scorer.

Trains ``microsoft/deberta-v3-base`` on the exported JSONL splits and evaluates
each epoch on the disjoint validation split. The best checkpoint (by
validation exact-accuracy) is saved under ``--output-dir/best`` and a manifest
records the run configuration and final metrics.

Two head modes are supported:

- ``single`` — one 7-way classifier (``0..5`` + ``N/A``);
- ``dual``   — a shared encoder with a numeric score head (``0..5``) and an
  independent availability head (``available`` vs ``N/A``). The dual head is
  the default and matches the production semantics where N/A is a separate
  decision from the numeric score.
"""
from __future__ import annotations

import argparse
import json
import os
import random
import time
from dataclasses import dataclass

import numpy as np
import torch
from torch.utils.data import DataLoader
from tqdm import tqdm

from src.python.ai_scorer.training.cross_encoder import DEFAULT_BASE_MODEL, DEFAULT_MAX_LENGTH, NA_ID
from src.python.ai_scorer.training.cross_encoder.dataset import (
    CrossEncoderDataset,
    load_records,
)
from src.python.ai_scorer.training.cross_encoder.loss import (
    CrossEncoderLoss,
    DualHeadLoss,
    compute_availability_weights,
    compute_class_weights,
)
from src.python.ai_scorer.training.cross_encoder.model import (
    CrossEncoderTwoHead,
    load_model_and_tokenizer,
    predict_two_head,
    resolve_device,
    save_checkpoint,
)


@dataclass
class EvalOutcome:
    exact_accuracy: float
    within_one_accuracy: float
    mean_abs_error: float
    na_f1: float
    loss: float


def _label_id_to_score(label_id: int) -> tuple[int | None, bool]:
    """Return (score, score_available) for a predicted/expected label id."""
    if label_id == NA_ID:
        return None, False
    return label_id, True


def _accumulate(pred: int, gold: int, acc: dict) -> None:
    pred_score, pred_avail = _label_id_to_score(pred)
    gold_score, gold_avail = _label_id_to_score(gold)

    acc["total"] += 1
    if pred_avail == gold_avail and (not gold_avail or pred_score == gold_score):
        acc["exact"] += 1
    if gold_avail and pred_avail:
        diff = abs(pred_score - gold_score)
        if diff <= 1:
            acc["within_one"] += 1
        acc["mae_sum"] += diff
        acc["mae_count"] += 1
    if not gold_avail and not pred_avail:
        acc["na_tp"] += 1
    elif not gold_avail and pred_avail:
        acc["na_fn"] += 1
    elif gold_avail and not pred_avail:
        acc["na_fp"] += 1


def _finish(acc: dict, loss_sum: float) -> EvalOutcome:
    total = acc["total"]
    na_precision = acc["na_tp"] / (acc["na_tp"] + acc["na_fp"]) if (acc["na_tp"] + acc["na_fp"]) else 0.0
    na_recall = acc["na_tp"] / (acc["na_tp"] + acc["na_fn"]) if (acc["na_tp"] + acc["na_fn"]) else 0.0
    na_f1 = 2 * na_precision * na_recall / (na_precision + na_recall) if (na_precision + na_recall) else 0.0
    return EvalOutcome(
        exact_accuracy=acc["exact"] / total if total else 0.0,
        within_one_accuracy=acc["within_one"] / acc["mae_count"] if acc["mae_count"] else 0.0,
        mean_abs_error=acc["mae_sum"] / acc["mae_count"] if acc["mae_count"] else 0.0,
        na_f1=na_f1,
        loss=loss_sum / total if total else 0.0,
    )


def _new_accumulator() -> dict:
    return {
        "total": 0, "exact": 0, "within_one": 0,
        "mae_sum": 0.0, "mae_count": 0,
        "na_tp": 0, "na_fp": 0, "na_fn": 0,
    }


def _evaluate_single(model, loader, device, loss_fn) -> EvalOutcome:
    model.eval()
    acc = _new_accumulator()
    loss_sum = 0.0
    with torch.no_grad():
        for batch in loader:
            inputs = {k: v.to(device) for k, v in batch.items() if k != "labels"}
            labels = batch["labels"].to(device)
            logits = model(**inputs).logits
            loss = loss_fn(logits, labels)
            loss_sum += loss.item() * labels.size(0)
            preds = logits.argmax(dim=-1)
            for pred, gold in zip(preds.tolist(), labels.tolist()):
                _accumulate(pred, gold, acc)
    return _finish(acc, loss_sum)


def _evaluate_dual(model, loader, device, loss_fn) -> EvalOutcome:
    model.eval()
    acc = _new_accumulator()
    loss_sum = 0.0
    with torch.no_grad():
        for batch in loader:
            labels = batch["labels"].to(device)
            inputs = {k: v.to(device) for k, v in batch.items() if k in ("input_ids", "attention_mask", "token_type_ids")}
            score_logits, availability_logits = model(**inputs)
            loss = loss_fn(score_logits, availability_logits, labels)
            loss_sum += loss.item() * labels.size(0)
            preds = _two_head_to_labels(score_logits, availability_logits)
            for pred, gold in zip(preds, labels.tolist()):
                _accumulate(pred, gold, acc)
    return _finish(acc, loss_sum)


def _two_head_to_labels(score_logits, availability_logits) -> list[int]:
    score_ids = score_logits.argmax(dim=-1)
    availability_ids = availability_logits.argmax(dim=-1)
    return [NA_ID if avail == 1 else score for score, avail in zip(score_ids.tolist(), availability_ids.tolist())]


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Fine-tune a cross-encoder for AI scoring")
    parser.add_argument("--train", default="src/python/ai_scorer/training/data/export/train.jsonl")
    parser.add_argument("--val", default="src/python/ai_scorer/training/data/export/val.jsonl")
    parser.add_argument("--base-model", default=DEFAULT_BASE_MODEL)
    parser.add_argument("--output-dir", default="checkpoints/cross_encoder_deberta_v3_base")
    parser.add_argument("--head-mode", choices=("single", "dual"), default="dual")
    parser.add_argument("--epochs", type=int, default=5)
    parser.add_argument("--batch-size", type=int, default=4)
    parser.add_argument("--grad-accum", type=int, default=4)
    parser.add_argument("--lr", type=float, default=2e-5)
    parser.add_argument("--weight-decay", type=float, default=0.01)
    parser.add_argument("--max-length", type=int, default=DEFAULT_MAX_LENGTH)
    parser.add_argument("--loss-mode", choices=("weighted_ce", "ordinal_ce"), default="weighted_ce")
    parser.add_argument("--alpha", type=float, default=0.15, help="Adjacent-score smoothing")
    parser.add_argument("--availability-scale", type=float, default=1.0, help="Weight of the availability head in dual mode")
    parser.add_argument("--seed", type=int, default=42)
    parser.add_argument("--num-workers", type=int, default=0)
    args = parser.parse_args(argv)

    random.seed(args.seed)
    np.random.seed(args.seed)
    torch.manual_seed(args.seed)

    device = resolve_device()
    print(f"[cross-encoder] device={device} head_mode={args.head_mode}")

    if args.head_mode == "dual":
        model = CrossEncoderTwoHead(args.base_model)
        tokenizer = model.tokenizer
    else:
        model, tokenizer = load_model_and_tokenizer(args.base_model)
    model.to(device)

    train_records = load_records(args.train)
    val_records = load_records(args.val)
    print(f"[cross-encoder] train={len(train_records)} val={len(val_records)}")

    train_dataset = CrossEncoderDataset(train_records, tokenizer, max_length=args.max_length)
    val_dataset = CrossEncoderDataset(val_records, tokenizer, max_length=args.max_length)

    train_label_ids = [r.label_id for r in train_records]
    if args.head_mode == "dual":
        loss_fn = DualHeadLoss(
            score_class_weights=compute_class_weights(train_label_ids)[:6].to(device),
            availability_class_weights=compute_availability_weights(train_label_ids).to(device),
            alpha=args.alpha,
            availability_scale=args.availability_scale,
        )
    else:
        loss_fn = CrossEncoderLoss(
            class_weights=compute_class_weights(train_label_ids).to(device),
            ordinal=(args.loss_mode == "ordinal_ce"),
            alpha=args.alpha,
        )

    train_loader = DataLoader(
        train_dataset,
        batch_size=args.batch_size,
        shuffle=True,
        num_workers=args.num_workers,
        collate_fn=train_dataset.collate_fn,
    )
    val_loader = DataLoader(
        val_dataset,
        batch_size=args.batch_size,
        shuffle=False,
        num_workers=args.num_workers,
        collate_fn=val_dataset.collate_fn,
    )

    optimizer = torch.optim.AdamW(model.parameters(), lr=args.lr, weight_decay=args.weight_decay)
    total_steps = (len(train_loader) // args.grad_accum) * args.epochs
    warmup = max(1, total_steps // 10)

    def lr_lambda(step: int) -> float:
        if step < warmup:
            return step / warmup
        progress = (step - warmup) / max(1, total_steps - warmup)
        return 0.5 * (1 + np.cos(np.pi * progress))

    scheduler = torch.optim.lr_scheduler.LambdaLR(optimizer, lr_lambda)

    best_exact = -1.0
    os.makedirs(args.output_dir, exist_ok=True)
    start = time.time()

    for epoch in range(1, args.epochs + 1):
        model.train()
        running_loss = 0.0
        optimizer.zero_grad()
        progress = tqdm(train_loader, desc=f"epoch {epoch}/{args.epochs}")
        for step, batch in enumerate(progress):
            labels = batch["labels"].to(device)
            if args.head_mode == "dual":
                inputs = {k: v.to(device) for k, v in batch.items() if k in ("input_ids", "attention_mask", "token_type_ids")}
                score_logits, availability_logits = model(**inputs)
                loss = loss_fn(score_logits, availability_logits, labels)
            else:
                inputs = {k: v.to(device) for k, v in batch.items() if k != "labels"}
                loss = loss_fn(model(**inputs).logits, labels)
            loss = loss / args.grad_accum
            loss.backward()
            running_loss += loss.item() * args.grad_accum

            if (step + 1) % args.grad_accum == 0:
                optimizer.step()
                scheduler.step()
                optimizer.zero_grad()

            progress.set_postfix(loss=f"{running_loss / (step + 1):.4f}")

        if args.head_mode == "dual":
            val_outcome = _evaluate_dual(model, val_loader, device, loss_fn)
        else:
            val_outcome = _evaluate_single(model, val_loader, device, loss_fn)
        print(
            f"[cross-encoder] epoch={epoch} "
            f"train_loss={running_loss / max(1, len(train_loader)):.4f} "
            f"val_loss={val_outcome.loss:.4f} "
            f"val_exact={val_outcome.exact_accuracy:.3f} "
            f"val_within1={val_outcome.within_one_accuracy:.3f} "
            f"val_mae={val_outcome.mean_abs_error:.3f} "
            f"val_na_f1={val_outcome.na_f1:.3f}"
        )

        if val_outcome.exact_accuracy > best_exact:
            best_exact = val_outcome.exact_accuracy
            if args.head_mode == "dual":
                model.save_pretrained(os.path.join(args.output_dir, "best"))
            else:
                save_checkpoint(model, tokenizer, os.path.join(args.output_dir, "best"))
            print(f"[cross-encoder] saved best checkpoint (val_exact={best_exact:.3f})")

    elapsed = time.time() - start
    manifest = {
        "base_model": args.base_model,
        "head_mode": args.head_mode,
        "loss_mode": args.loss_mode,
        "alpha": args.alpha,
        "availability_scale": args.availability_scale,
        "epochs": args.epochs,
        "batch_size": args.batch_size,
        "grad_accum": args.grad_accum,
        "lr": args.lr,
        "weight_decay": args.weight_decay,
        "max_length": args.max_length,
        "seed": args.seed,
        "train_count": len(train_records),
        "val_count": len(val_records),
        "best_val_exact_accuracy": best_exact,
        "elapsed_seconds": round(elapsed, 2),
    }
    manifest_path = os.path.join(args.output_dir, "manifest.json")
    with open(manifest_path, "w", encoding="utf-8") as handle:
        json.dump(manifest, handle, indent=2)
    print(f"[cross-encoder] manifest={manifest_path}")

    return 0


if __name__ == "__main__":
    raise SystemExit(main())
