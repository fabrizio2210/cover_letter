#!/usr/bin/env bash
# eval-cross-encoder.sh — benchmark a trained cross-encoder against the canonical golden set.
#
# Usage:
#   bash scripts/eval-cross-encoder.sh <checkpoint-dir> [fixture.json]
#
# Environment variables:
#   CE_FIXTURES       Canonical fixture path (default: evals/data/canonical/v1.json)
#   CE_OUTPUT_DIR     Report output directory
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

PYTHON="${CE_PYTHON:-.venv/bin/python}"

CHECKPOINT="${1:-checkpoints/cross_encoder_deberta_v3_base/best}"
CE_FIXTURES="${2:-${CE_FIXTURES:-src/python/ai_scorer/evals/data/canonical/v1.json}}"
CE_OUTPUT_DIR="${CE_OUTPUT_DIR:-eval-results/cross_encoder}"

echo "[eval-cross-encoder] checkpoint=$CHECKPOINT"
echo "[eval-cross-encoder] fixtures=$CE_FIXTURES"
echo "[eval-cross-encoder] output-dir=$CE_OUTPUT_DIR"

PYTHONPATH="$REPO_ROOT" "$PYTHON" -m src.python.ai_scorer.training.cross_encoder.benchmark \
  --checkpoint "$CHECKPOINT" \
  --fixtures "$CE_FIXTURES" \
  --output-dir "$CE_OUTPUT_DIR"
