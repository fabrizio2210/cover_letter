"""Model helpers for the cross-encoder scorer."""
from __future__ import annotations

import os
from typing import Any

import torch
import torch.nn as nn

from src.python.ai_scorer.training.cross_encoder import (
    DEFAULT_BASE_MODEL,
    NUM_AVAILABILITY_CLASSES,
    NUM_CLASSES,
    NUM_SCORE_CLASSES,
)


def resolve_device() -> torch.device:
    if torch.cuda.is_available():
        return torch.device("cuda")
    if getattr(torch, "xpu", None) is not None and torch.xpu.is_available():
        return torch.device("xpu")
    return torch.device("cpu")


def load_model_and_tokenizer(base_model: str = DEFAULT_BASE_MODEL) -> tuple[Any, Any]:
    from transformers import AutoModelForSequenceClassification, AutoTokenizer

    tokenizer = AutoTokenizer.from_pretrained(base_model)
    model = AutoModelForSequenceClassification.from_pretrained(
        base_model,
        num_labels=NUM_CLASSES,
        problem_type="single_label_classification",
    )
    return model, tokenizer


def load_checkpoint(checkpoint_dir: str, device: torch.device | None = None) -> tuple[Any, Any]:
    """Load a saved cross-encoder checkpoint (model + tokenizer)."""
    from transformers import AutoModelForSequenceClassification, AutoTokenizer

    tokenizer = AutoTokenizer.from_pretrained(checkpoint_dir)
    model = AutoModelForSequenceClassification.from_pretrained(
        checkpoint_dir,
        num_labels=NUM_CLASSES,
    )
    if device is None:
        device = resolve_device()
    model.to(device)
    model.eval()
    return model, tokenizer


def save_checkpoint(model: Any, tokenizer: Any, output_dir: str) -> None:
    os.makedirs(output_dir, exist_ok=True)
    model.save_pretrained(output_dir)
    tokenizer.save_pretrained(output_dir)


@torch.no_grad()
def predict_batch(model: Any, tokenizer: Any, queries: list[str], documents: list[str], device: torch.device, max_length: int = 512) -> list[int]:
    """Return the predicted label id (0..6) for a batch of pairs."""
    encoded = tokenizer(
        list(queries),
        list(documents),
        max_length=max_length,
        padding=True,
        truncation="only_second",
        return_tensors="pt",
    )
    encoded = {key: value.to(device) for key, value in encoded.items()}
    logits = model(**encoded).logits
    return logits.argmax(dim=-1).tolist()


class CrossEncoderTwoHead(nn.Module):
    """Shared encoder with a numeric-score head and an availability head.

    The availability head models the independent ``N/A`` decision; the score
    head models ``0..5`` only. This prevents the rare ``N/A`` class from being
    drowned out by the numeric classes in a single softmax.
    """

    def __init__(self, base_model: str = DEFAULT_BASE_MODEL) -> None:
        super().__init__()
        from transformers import AutoTokenizer, DebertaV2Model

        self.encoder = DebertaV2Model.from_pretrained(base_model)
        hidden = self.encoder.config.hidden_size
        self.score_head = nn.Linear(hidden, NUM_SCORE_CLASSES)
        self.availability_head = nn.Linear(hidden, NUM_AVAILABILITY_CLASSES)
        self.tokenizer = AutoTokenizer.from_pretrained(base_model)

    def forward(self, input_ids, attention_mask=None, token_type_ids=None):
        outputs = self.encoder(
            input_ids=input_ids,
            attention_mask=attention_mask,
            token_type_ids=token_type_ids,
        )
        pooled = outputs.last_hidden_state[:, 0]
        score_logits = self.score_head(pooled)
        availability_logits = self.availability_head(pooled)
        return score_logits, availability_logits

    def save_pretrained(self, output_dir: str) -> None:
        os.makedirs(output_dir, exist_ok=True)
        torch.save(self.state_dict(), os.path.join(output_dir, "pytorch_model.bin"))
        self.tokenizer.save_pretrained(output_dir)

    @classmethod
    def from_pretrained(cls, checkpoint_dir: str, base_model: str = DEFAULT_BASE_MODEL) -> "CrossEncoderTwoHead":
        model = cls(base_model=base_model)
        state_path = os.path.join(checkpoint_dir, "pytorch_model.bin")
        model.load_state_dict(torch.load(state_path, map_location="cpu"))
        return model


@torch.no_grad()
def predict_two_head(
    model: CrossEncoderTwoHead,
    queries: list[str],
    documents: list[str],
    device: torch.device,
    max_length: int = 256,
) -> list[int]:
    """Return predicted label id (0..6) using the two-head decision rule.

    If the availability head votes N/A, the combined label is 6 (N/A);
    otherwise it is the argmax of the numeric score head.
    """
    encoded = model.tokenizer(
        list(queries),
        list(documents),
        max_length=max_length,
        padding=True,
        truncation="only_second",
        return_tensors="pt",
    )
    encoded = {k: v.to(device) for k, v in encoded.items() if k in ("input_ids", "attention_mask", "token_type_ids")}
    score_logits, availability_logits = model(**encoded)
    score_ids = score_logits.argmax(dim=-1)
    availability_ids = availability_logits.argmax(dim=-1)  # 0=available, 1=N/A
    result = []
    for score_id, avail_id in zip(score_ids.tolist(), availability_ids.tolist()):
        result.append(6 if avail_id == 1 else score_id)
    return result
