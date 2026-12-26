"""Task-specific cross-encoder fine-tuning for AI scoring.

This package trains a ~140M parameter sentence-pair classifier
(microsoft/deberta-v3-base) to score one preference against one job posting,
mapping the pair directly to the seven production outcomes ``0..5`` plus ``N/A``.

It is intentionally separate from the causal-LM LoRA workflow in the parent
``training`` package: the cross-encoder does not generate text, it classifies.
"""
from __future__ import annotations

LABEL2ID = {"0": 0, "1": 1, "2": 2, "3": 3, "4": 4, "5": 5, "N/A": 6}
ID2LABEL = {v: k for k, v in LABEL2ID.items()}
NUM_CLASSES = len(LABEL2ID)

# Two-head variant: the numeric score (0..5) and the availability decision
# (available vs N/A) are modeled as two independent classification heads over a
# shared encoder, mirroring the production semantics where N/A is a separate
# decision from the numeric score (#32 / #43).
NA_ID = LABEL2ID["N/A"]
NUM_SCORE_CLASSES = 6
NUM_AVAILABILITY_CLASSES = 2

DEFAULT_BASE_MODEL = "microsoft/deberta-v3-base"
DEFAULT_MAX_LENGTH = 256
