#!/usr/bin/env bash
# eval-scorer.sh — run the Gemini Decisions benchmark against canonical fixtures.
#
# Usage:
#   bash scripts/eval-scorer.sh [decision-model] [fixture.json]
#
# Environment:
#   GEMINI_TOKEN / GEMINI_API_KEY   Gemini API credentials
#   GEMINI_DECISION_MODEL           Default decision model (gemini-decision-2)
#   EVAL_FIXTURES                   Fixture path
#   EVAL_OUTPUT_DIR                 Artifact output directory
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

MODEL="${1:-${GEMINI_DECISION_MODEL:-gemini-decision-2}}"
FIXTURES="${2:-${EVAL_FIXTURES:-src/python/ai_scorer/evals/data/canonical/v1.json}}"
OUTPUT_DIR="${EVAL_OUTPUT_DIR:-eval-results/decision-model}"

echo "[eval-scorer] Decision model: $MODEL"
echo "[eval-scorer] Fixtures      : $FIXTURES"
echo "[eval-scorer] Output dir    : $OUTPUT_DIR"

PYTHONPATH="$REPO_ROOT" python3 -m src.python.ai_scorer.evals.decision_model.cli benchmark \
    --provider gemini-decision \
    --model "$MODEL" \
    --dataset "$FIXTURES" \
    --output-dir "$OUTPUT_DIR" \
    --allow-paid-calls
