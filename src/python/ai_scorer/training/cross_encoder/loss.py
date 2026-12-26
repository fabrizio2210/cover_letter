"""Loss functions for the cross-encoder scorer.

Single-head modes:

- ``weighted_ce`` — plain cross-entropy with inverse-frequency class weights so
  rare classes (1, 2, N/A) are not drowned out by the dominant 4/0 labels;
- ``ordinal_ce`` — weighted cross-entropy with soft-label smoothing across
  adjacent *numeric* classes (predicting 4 when the truth is 5 is a small
  mistake, predicting 0 is a large one). ``N/A`` stays isolated from the
  numeric scale.

Two-head loss:

- ``DualHeadLoss`` — combines an ordinal-aware numeric score loss (masked on
  N/A examples) with a weighted binary availability loss, so the rare ``N/A``
  decision is learned independently of the numeric score.
"""
from __future__ import annotations

import torch
import torch.nn as nn
import torch.nn.functional as F

from src.python.ai_scorer.training.cross_encoder import (
    LABEL2ID,
    NUM_AVAILABILITY_CLASSES,
    NUM_CLASSES,
    NUM_SCORE_CLASSES,
)

NA_ID = LABEL2ID["N/A"]


def compute_class_weights(labels: list[int]) -> torch.Tensor:
    """Inverse-frequency class weights over ``0..5`` and ``N/A``."""
    counts = torch.zeros(NUM_CLASSES, dtype=torch.float32)
    for label in labels:
        counts[label] += 1.0
    counts = torch.clamp(counts, min=1.0)
    weights = counts.sum() / (NUM_CLASSES * counts)
    return weights


def compute_availability_weights(labels: list[int]) -> torch.Tensor:
    """Inverse-frequency weights for the two availability classes (0=available, 1=N/A)."""
    counts = torch.zeros(NUM_AVAILABILITY_CLASSES, dtype=torch.float32)
    for label in labels:
        counts[0 if label != NA_ID else 1] += 1.0
    counts = torch.clamp(counts, min=1.0)
    return counts.sum() / (NUM_AVAILABILITY_CLASSES * counts)


def _ordinal_target_distribution(label: int, alpha: float = 0.15) -> list[float]:
    """Build a soft target distribution over the 7 classes for ``label``."""
    dist = [0.0] * NUM_CLASSES
    if label == NA_ID:
        dist[NA_ID] = 1.0
        return dist

    dist[label] = 1.0 - alpha
    # Distribute alpha across adjacent numeric classes only.
    neighbours = [candidate for candidate in (label - 1, label + 1) if 0 <= candidate <= 5]
    if neighbours:
        share = alpha / len(neighbours)
        for neighbour in neighbours:
            dist[neighbour] += share
    else:
        # Boundary score (0 or 5): keep the residual mass on itself.
        dist[label] += alpha
    return dist


def ordinal_target_tensor(labels: torch.Tensor, alpha: float = 0.15) -> torch.Tensor:
    """Convert a batch of hard label ids into smoothed target distributions."""
    rows = [_ordinal_target_distribution(int(label), alpha=alpha) for label in labels]
    return torch.tensor(rows, dtype=torch.float32, device=labels.device)


def _numeric_ordinal_target(label: int, n_classes: int, alpha: float) -> list[float]:
    """Soft target over ``n_classes`` numeric classes with adjacency smoothing."""
    dist = [0.0] * n_classes
    dist[label] = 1.0 - alpha
    neighbours = [c for c in (label - 1, label + 1) if 0 <= c < n_classes]
    if neighbours:
        share = alpha / len(neighbours)
        for neighbour in neighbours:
            dist[neighbour] += share
    else:
        dist[label] += alpha
    return dist


class CrossEncoderLoss(nn.Module):
    """Weighted cross-entropy with optional ordinal-aware label smoothing."""

    def __init__(self, class_weights: torch.Tensor | None = None, ordinal: bool = False, alpha: float = 0.15) -> None:
        super().__init__()
        self.ordinal = ordinal
        self.alpha = alpha
        if class_weights is not None:
            self.register_buffer("class_weights", class_weights)
        else:
            self.class_weights = None

    def forward(self, logits: torch.Tensor, labels: torch.Tensor) -> torch.Tensor:
        if self.ordinal:
            target = ordinal_target_tensor(labels, alpha=self.alpha)
            log_probs = F.log_softmax(logits, dim=-1)
            loss = -(target * log_probs).sum(dim=-1)
        else:
            loss = F.cross_entropy(logits, labels, weight=self.class_weights, reduction="none")
        return loss.mean()


class DualHeadLoss(nn.Module):
    """Ordinal score loss (masked on N/A) + weighted availability loss."""

    def __init__(
        self,
        score_class_weights: torch.Tensor | None = None,
        availability_class_weights: torch.Tensor | None = None,
        alpha: float = 0.15,
        availability_scale: float = 1.0,
    ) -> None:
        super().__init__()
        self.alpha = alpha
        self.availability_scale = availability_scale
        if score_class_weights is not None:
            self.register_buffer("score_class_weights", score_class_weights)
        else:
            self.score_class_weights = None
        if availability_class_weights is not None:
            self.register_buffer("availability_class_weights", availability_class_weights)
        else:
            self.availability_class_weights = None

    def forward(
        self,
        score_logits: torch.Tensor,
        availability_logits: torch.Tensor,
        labels: torch.Tensor,
    ) -> torch.Tensor:
        # labels are combined ids: 0..5 numeric, 6 = N/A.
        score_labels = labels.clone()
        score_mask = score_labels != NA_ID
        score_labels[~score_mask] = 0  # placeholder; masked out below
        availability_labels = (labels == NA_ID).long()

        # Numeric score loss with ordinal smoothing over 6 classes, masked on N/A.
        if score_mask.any():
            target = torch.tensor(
                [_numeric_ordinal_target(int(label), NUM_SCORE_CLASSES, self.alpha) for label in score_labels[score_mask]],
                dtype=torch.float32,
                device=score_logits.device,
            )
            log_probs = F.log_softmax(score_logits[score_mask], dim=-1)
            score_loss = -(target * log_probs).sum(dim=-1).mean()
        else:
            score_loss = score_logits.sum() * 0.0

        # Availability loss.
        availability_loss = F.cross_entropy(
            availability_logits,
            availability_labels,
            weight=self.availability_class_weights,
        )

        return score_loss + self.availability_scale * availability_loss
