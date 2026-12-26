#!/usr/bin/env bash
# train-cross-encoder.sh — fine-tune the cross-encoder scorer on the exported JSONL splits.
#
# Usage:
#   bash scripts/train-cross-encoder.sh [--epochs 5] [--batch-size 8] [--lr 2e-5] ...
#
# Environment variables:
#   CE_TRAIN           Path to training JSONL (default: training/data/export/train.jsonl)
#   CE_VAL             Path to validation JSONL (default: training/data/export/val.jsonl)
#   CE_BASE_MODEL      Hugging Face base model (default: microsoft/deberta-v3-base)
#   CE_OUTPUT_DIR      Checkpoint output directory
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

PYTHON="${CE_PYTHON:-.venv/bin/python}"

CE_TRAIN="${CE_TRAIN:-src/python/ai_scorer/training/data/export/train.jsonl}"
CE_VAL="${CE_VAL:-src/python/ai_scorer/training/data/export/val.jsonl}"
CE_BASE_MODEL="${CE_BASE_MODEL:-microsoft/deberta-v3-base}"
CE_OUTPUT_DIR="${CE_OUTPUT_DIR:-checkpoints/cross_encoder_deberta_v3_base}"

echo "[train-cross-encoder] train=$CE_TRAIN"
echo "[train-cross-encoder] val=$CE_VAL"
echo "[train-cross-encoder] base-model=$CE_BASE_MODEL"
echo "[train-cross-encoder] output-dir=$CE_OUTPUT_DIR"

PYTHONPATH="$REPO_ROOT" "$PYTHON" -m src.python.ai_scorer.training.cross_encoder.train \
  --train "$CE_TRAIN" \
  --val "$CE_VAL" \
  --base-model "$CE_BASE_MODEL" \
  --output-dir "$CE_OUTPUT_DIR" \
  "$@"
