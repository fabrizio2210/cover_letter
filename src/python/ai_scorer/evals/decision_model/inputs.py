from __future__ import annotations

import json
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


def _snippets_from_user_prompt(user_prompt: str) -> list[str]:
    marker = "Relevant Context Snippets:\n"
    if marker not in user_prompt:
        return []
    block = user_prompt.split(marker, 1)[1]
    lines = []
    for line in block.splitlines():
        stripped = line.strip()
        if not stripped or not stripped.startswith("- "):
            continue
        snippet = stripped[2:].strip()
        if snippet and snippet != "(no relevant snippets available)":
            lines.append(snippet)
    return lines


def _case_from_fixture_item(item: dict, input_basis: str) -> PreferenceCase:
    return PreferenceCase(
        case_id=str(item.get("case_id", "")),
        job_fingerprint=str(item.get("job_fingerprint", "")),
        fingerprint_basis=str(item.get("fingerprint_basis", "")),
        title=str(item.get("title", "")),
        location=str(item.get("location", "")),
        description=str(item.get("description", "")),
        relevant_snippets=list(item.get("relevant_snippets", []) or []),
        rendered_user_prompt=str(item.get("user_prompt", "") or ""),
        preference_key=str(item.get("preference_key", "")),
        preference_guidance=str(item.get("preference_guidance", "")),
        expected_score=item.get("expected_score", item.get("label_score")),
        expected_score_available=item.get(
            "expected_score_available",
            item.get("label_available"),
        ),
        tags=list(item.get("tags", []) or []),
        input_basis=input_basis,
    )


def _case_from_training_jsonl_record(record: dict, input_basis: str) -> PreferenceCase:
    meta = record.get("meta") if isinstance(record.get("meta"), dict) else {}
    messages = record.get("messages") if isinstance(record.get("messages"), list) else []
    system_prompt = ""
    user_prompt = str(record.get("user_prompt", "") or "")
    for message in messages:
        if not isinstance(message, dict):
            continue
        if message.get("role") == "system" and not system_prompt:
            system_prompt = str(message.get("content", "") or "")
        if message.get("role") == "user":
            user_prompt = str(message.get("content", "") or "")
            break
    assistant = None
    for message in messages:
        if isinstance(message, dict) and message.get("role") == "assistant":
            assistant = str(message.get("content", "") or "").strip()
            break

    expected_score = meta.get("expected_score", meta.get("label_score"))
    expected_available = meta.get("expected_score_available", meta.get("label_available"))
    if expected_available is None and assistant is not None:
        if assistant.lower() in {"n/a", "na"}:
            expected_available = False
            expected_score = None
        elif assistant.isdigit():
            expected_available = True
            expected_score = int(assistant)

    relevant_snippets = meta.get("relevant_snippets")
    if relevant_snippets is None:
        relevant_snippets = _snippets_from_user_prompt(user_prompt)

    return PreferenceCase(
        case_id=str(meta.get("case_id", record.get("case_id", ""))),
        job_fingerprint=str(meta.get("job_fingerprint", record.get("job_fingerprint", ""))),
        fingerprint_basis=str(meta.get("fingerprint_basis", record.get("fingerprint_basis", ""))),
        title=str(record.get("title", meta.get("title", "") or "")),
        location=str(record.get("location", meta.get("location", "") or "")),
        description=str(record.get("description", "") or ""),
        relevant_snippets=list(relevant_snippets or []),
        rendered_user_prompt=user_prompt,
        preference_key=str(meta.get("preference_key", record.get("preference_key", ""))),
        preference_guidance=str(
            meta.get("preference_guidance", record.get("preference_guidance", "") or "")
        ),
        expected_score=expected_score,
        expected_score_available=expected_available,
        tags=list(meta.get("tags", record.get("tags", [])) or []),
        input_basis=input_basis,
    )


def _resolve_basis(path: str, raw_cases: list[dict], requested: str) -> str:
    if requested in SUPPORTED_INPUT_BASES:
        return requested
    if requested != "auto":
        raise ValueError(f"Unsupported input basis: {requested}")
    if path.endswith(".jsonl"):
        return SNIPPETS_BASIS
    for item in raw_cases:
        if item.get("relevant_snippets") or item.get("user_prompt"):
            if not item.get("description"):
                return SNIPPETS_BASIS
    return FULL_DOCUMENT_BASIS


def _load_json_cases(path: str) -> list[dict]:
    with open(path, "r", encoding="utf-8") as handle:
        raw = json.load(handle)
    if isinstance(raw, list):
        return [item for item in raw if isinstance(item, dict)]
    if isinstance(raw, dict) and isinstance(raw.get("cases"), list):
        return [item for item in raw["cases"] if isinstance(item, dict)]
    raise ValueError(f"Unexpected dataset format in {path}: expected array or {{meta, cases}}")


def _load_jsonl_cases(path: str) -> list[dict]:
    cases = []
    with open(path, "r", encoding="utf-8") as handle:
        for line_number, line in enumerate(handle, start=1):
            stripped = line.strip()
            if not stripped:
                continue
            try:
                item = json.loads(stripped)
            except json.JSONDecodeError as exc:
                raise ValueError(f"Invalid JSON at {path}:{line_number}: {exc}") from exc
            if isinstance(item, dict):
                cases.append(item)
    return cases


def load_dataset(path: str, input_basis: str = "auto") -> tuple[list[PreferenceCase], str]:
    if path.endswith(".jsonl"):
        raw_cases = _load_jsonl_cases(path)
    else:
        raw_cases = _load_json_cases(path)
    if not raw_cases:
        raise ValueError(f"Dataset is empty: {path}")
    basis = _resolve_basis(path, raw_cases, input_basis)
    if path.endswith(".jsonl"):
        cases = [_case_from_training_jsonl_record(item, basis) for item in raw_cases]
    else:
        cases = [_case_from_fixture_item(item, basis) for item in raw_cases]
    for index, case in enumerate(cases):
        if not case.case_id:
            raise ValueError(f"case[{index}] is missing case_id")
        if not case.preference_key:
            raise ValueError(f"case[{index}] is missing preference_key")
        if not case.job_fingerprint:
            raise ValueError(f"case[{index}] is missing job_fingerprint")
        if basis == SNIPPETS_BASIS:
            if not case.relevant_snippets and not case.rendered_user_prompt:
                raise ValueError(
                    f"case[{index}] {case.case_id!r} has no snippets for snippets basis"
                )
        elif not case.description:
            raise ValueError(
                f"case[{index}] {case.case_id!r} has no description for full_document basis"
            )
    return cases, basis


def group_cases_by_job(cases: list[PreferenceCase]) -> list[JobBatch]:
    batches: dict[str, JobBatch] = {}
    order: list[str] = []
    for case in cases:
        batch = batches.get(case.job_fingerprint)
        if batch is None:
            batch = JobBatch(
                job_fingerprint=case.job_fingerprint,
                fingerprint_basis=case.fingerprint_basis,
                title=case.title,
                location=case.location,
                description=case.description,
                input_basis=case.input_basis,
                preferences=[],
            )
            batches[case.job_fingerprint] = batch
            order.append(case.job_fingerprint)
        batch.preferences.append(case)
    return [batches[key] for key in order]


def chunk_batches(batches: list[JobBatch], max_preferences: int = 0) -> list[JobBatch]:
    if max_preferences <= 0:
        return batches
    output: list[JobBatch] = []
    for batch in batches:
        for start in range(0, len(batch.preferences), max_preferences):
            chunk = batch.preferences[start:start + max_preferences]
            output.append(
                JobBatch(
                    job_fingerprint=batch.job_fingerprint,
                    fingerprint_basis=batch.fingerprint_basis,
                    title=batch.title,
                    location=batch.location,
                    description=batch.description,
                    input_basis=batch.input_basis,
                    preferences=chunk,
                )
            )
    return output


def dataset_statistics(cases: list[PreferenceCase], batches: list[JobBatch]) -> dict[str, Any]:
    unique_jobs = len({case.job_fingerprint for case in cases})
    return {
        "cases": len(cases),
        "preferences": len(cases),
        "unique_jobs": unique_jobs,
        "requests": len(batches),
        "observed_preferences_per_job": (len(cases) / unique_jobs) if unique_jobs else 0.0,
    }
