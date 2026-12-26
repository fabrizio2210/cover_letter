"""Data adapter that turns exported chat JSONL splits into cross-encoder pairs.

The exported JSONL (``training/data/export/{train,val}.jsonl``) stores each case
as a chat transcript:

- ``system``: the scoring rubric (ignored by the cross-encoder, it is baked in
  during fine-tuning);
- ``user``: ``Preference Guidance``, ``Job Title``, ``Job Location`` and
  ``Relevant Context Snippets``;
- ``assistant``: the ground-truth label (``0..5`` or ``N/A``);
- ``meta``: ``case_id``, ``job_fingerprint``, ``preference_key``, ...

For the cross-encoder we keep the exact production surface used by
``ai_scorer.build_prompt``: the query is the preference guidance and the
document is the title + location + retrieved snippets.
"""
from __future__ import annotations

import json
import re
from pathlib import Path
from typing import Any

import torch
from torch.utils.data import Dataset

from src.python.ai_scorer.training.cross_encoder import LABEL2ID

_SNIPPET_LINE = re.compile(r"^\s*-\s+(.*)$")


class CrossEncoderRecord:
    """One preference/job pair with its ground-truth label."""

    def __init__(
        self,
        case_id: str,
        job_fingerprint: str,
        preference_key: str,
        query: str,
        title: str,
        location: str,
        snippets: list[str],
        label: str,
    ) -> None:
        self.case_id = case_id
        self.job_fingerprint = job_fingerprint
        self.preference_key = preference_key
        self.query = query
        self.title = title
        self.location = location
        self.snippets = snippets
        self.label = label

    @property
    def document(self) -> str:
        snippet_block = "\n".join(f"- {s}" for s in self.snippets)
        if not snippet_block:
            snippet_block = "- (no relevant snippets available)"
        return (
            f"Job Title: {self.title}\n"
            f"Job Location: {self.location}\n"
            "Relevant Context Snippets:\n"
            f"{snippet_block}\n"
        )

    @property
    def label_id(self) -> int:
        if self.label not in LABEL2ID:
            raise ValueError(f"Unknown label: {self.label!r}")
        return LABEL2ID[self.label]


def _parse_user_content(content: str) -> tuple[str, str, str, list[str]]:
    """Parse the ``user`` message built by ``ai_scorer.build_prompt``."""
    guidance = ""
    title = ""
    location = ""
    snippets: list[str] = []

    in_snippets = False
    for raw_line in content.split("\n"):
        line = raw_line.rstrip("\n")
        if line.startswith("Preference Guidance:"):
            guidance = line[len("Preference Guidance:") :].strip()
            continue
        if line.startswith("Job Title:"):
            title = line[len("Job Title:") :].strip()
            continue
        if line.startswith("Job Location:"):
            location = line[len("Job Location:") :].strip()
            continue
        if line.startswith("Relevant Context Snippets:"):
            in_snippets = True
            continue
        if in_snippets:
            m = _SNIPPET_LINE.match(line)
            if m:
                snippet = m.group(1).strip()
                if snippet and snippet != "(no relevant snippets available)":
                    snippets.append(snippet)

    return guidance, title, location, snippets


def parse_jsonl_record(row: dict[str, Any]) -> CrossEncoderRecord:
    """Convert one exported JSONL object into a CrossEncoderRecord."""
    messages = row.get("messages") or []
    if len(messages) < 3:
        raise ValueError("record must contain system, user and assistant messages")

    user_content = ""
    for message in messages:
        if message.get("role") == "user":
            user_content = message.get("content", "")
            break
    assistant = messages[-1]
    label = str(assistant.get("content", "")).strip()

    meta = row.get("meta") or {}
    guidance, title, location, snippets = _parse_user_content(user_content)
    if not guidance:
        guidance = str(meta.get("preference_guidance", "") or "")

    return CrossEncoderRecord(
        case_id=str(meta.get("case_id", "") or ""),
        job_fingerprint=str(meta.get("job_fingerprint", "") or ""),
        preference_key=str(meta.get("preference_key", "") or ""),
        query=guidance,
        title=title,
        location=location,
        snippets=snippets,
        label=label,
    )


def load_records(path: str | Path) -> list[CrossEncoderRecord]:
    records: list[CrossEncoderRecord] = []
    with open(path, "r", encoding="utf-8") as handle:
        for line in handle:
            line = line.strip()
            if not line:
                continue
            records.append(parse_jsonl_record(json.loads(line)))
    return records


class CrossEncoderDataset(Dataset):
    """PyTorch dataset over cross-encoder records.

    Records are tokenized lazily in :meth:`collate_fn` with dynamic per-batch
    padding (rather than padding every sample to ``max_length``), which keeps
    CPU/RAM usage proportional to the actual snippet length.
    """

    def __init__(
        self,
        records: list[CrossEncoderRecord],
        tokenizer: Any,
        max_length: int = 256,
    ) -> None:
        self.records = records
        self.tokenizer = tokenizer
        self.max_length = max_length

    def __len__(self) -> int:
        return len(self.records)

    def __getitem__(self, index: int) -> dict[str, Any]:
        record = self.records[index]
        return {
            "query": record.query,
            "document": record.document,
            "labels": record.label_id,
        }

    def collate_fn(self, batch: list[dict[str, Any]]) -> dict[str, torch.Tensor]:
        queries = [item["query"] for item in batch]
        documents = [item["document"] for item in batch]
        labels = torch.tensor([item["labels"] for item in batch], dtype=torch.long)
        encoded = self.tokenizer(
            queries,
            documents,
            max_length=self.max_length,
            padding=True,
            truncation="only_second",
            return_tensors="pt",
        )
        encoded["labels"] = labels
        return encoded
