from __future__ import annotations

from dataclasses import dataclass, field
from typing import Any, Optional

FULL_DOCUMENT_BASIS = "full_document"
SNIPPETS_BASIS = "snippets"
SUPPORTED_INPUT_BASES = {FULL_DOCUMENT_BASIS, SNIPPETS_BASIS}


@dataclass
class PreferenceCase:
    case_id: str
    job_fingerprint: str
    fingerprint_basis: str
    title: str
    location: str
    description: str
    relevant_snippets: list[str]
    rendered_user_prompt: str
    preference_key: str
    preference_guidance: str
    expected_score: Optional[int]
    expected_score_available: Optional[bool]
    tags: list = field(default_factory=list)
    input_basis: str = FULL_DOCUMENT_BASIS


@dataclass
class JobBatch:
    job_fingerprint: str
    fingerprint_basis: str
    title: str
    location: str
    description: str
    input_basis: str
    preferences: list[PreferenceCase]
