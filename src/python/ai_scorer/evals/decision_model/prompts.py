from __future__ import annotations

import hashlib
import json
import re
from typing import Any

from src.python.ai_scorer.evals.decision_model.inputs import (
    SNIPPETS_BASIS,
    JobBatch,
    PreferenceCase,
)
from src.python.ai_scorer.scoring_prompt import SCORING_SYSTEM_INSTRUCTION

PROMPT_TEMPLATE_VERSION = "decisions-noul-score-v1"
QUESTION_FORMULATION = "noul+score"

_RUBRIC_LINE = re.compile(r"^\s*-\s*([0-5])\s*=\s*(.+?)\s*$")


def _load_score_criteria() -> tuple[str, ...]:
    criteria: dict[str, str] = {}
    for line in SCORING_SYSTEM_INSTRUCTION.splitlines():
        match = _RUBRIC_LINE.match(line)
        if match:
            criteria[match.group(1)] = f"{match.group(1)} - {match.group(2)}"
    if len(criteria) != 6:
        raise RuntimeError(
            "Unable to extract the 0..5 scoring rubric from SCORING_SYSTEM_INSTRUCTION"
        )
    return tuple(criteria[str(index)] for index in range(6))


SCORE_CRITERIA = _load_score_criteria()
NOUL_CRITERIA = {
    "true_description": (
        "The posting provides meaningful evidence in its title, location, description, "
        "or context snippets to evaluate this preference."
    ),
    "false_description": (
        "The posting lacks enough evidence to make a judgment at all, for example only "
        "generic boilerplate or unrelated content."
    ),
}


def _stable_hash(value: Any) -> str:
    encoded = json.dumps(value, sort_keys=True, separators=(",", ":"), ensure_ascii=False)
    return hashlib.sha256(encoded.encode("utf-8")).hexdigest()


def _snippet_block(case: PreferenceCase) -> str:
    if not case.relevant_snippets:
        return "- (no relevant snippets available)"
    return "\n".join(f"- {snippet}" for snippet in case.relevant_snippets)


def _rendered_snippet_prompt(case: PreferenceCase) -> str:
    if case.rendered_user_prompt:
        return case.rendered_user_prompt.rstrip()
    return (
        f"Preference Guidance: {case.preference_guidance}\n\n"
        f"Job Title: {case.title}\n"
        f"Job Location: {case.location}\n"
        "Relevant Context Snippets:\n"
        f"{_snippet_block(case)}\n"
    ).rstrip()


def _full_document_input(batch: JobBatch) -> str:
    return (
        f"Title: {batch.title}\n"
        f"Location: {batch.location}\n\n"
        "Description:\n"
        f"{batch.description}"
    )


def _snippets_input(batch: JobBatch, group_ids: list[str]) -> str:
    blocks = []
    for case, group_id in zip(batch.preferences, group_ids):
        blocks.append(
            f"[group: {group_id}]\n"
            f"{_rendered_snippet_prompt(case)}"
        )
    return "\n\n".join(blocks)


def _group_id(index: int, preference_key: str) -> str:
    slug = re.sub(r"[^A-Za-z0-9_]+", "_", preference_key).strip("_") or "preference"
    return f"p{index}_{slug}"


def _context_note(group_id: str, input_basis: str) -> str:
    if input_basis != SNIPPETS_BASIS:
        return ""
    return (
        f" Use only the context block labelled [group: {group_id}] in the shared input "
        "for this preference."
    )


def build_questions(
    batch: JobBatch,
) -> tuple[dict[str, dict[str, Any]], dict[str, dict[str, Any]], list[str]]:
    questions: dict[str, dict[str, Any]] = {}
    question_map: dict[str, dict[str, Any]] = {}
    group_ids: list[str] = []

    for index, case in enumerate(batch.preferences):
        group_id = _group_id(index, case.preference_key)
        group_ids.append(group_id)
        context_note = _context_note(group_id, batch.input_basis)

        noul_key = f"{group_id}__noul"
        questions[noul_key] = {
            "type": "noul",
            "instructions": (
                f"Does the job posting contain enough meaningful evidence to evaluate "
                f"the preference '{case.preference_key}': {case.preference_guidance}? "
                "Prefer true whenever the title, location, description or snippets provide "
                "any meaningful evidence; choose false only when the posting lacks enough "
                "evidence to make a judgment at all."
                f"{context_note}"
            ),
            "criteria": dict(NOUL_CRITERIA),
        }
        question_map[noul_key] = {
            "case_id": case.case_id,
            "preference_key": case.preference_key,
            "type": "noul",
            "group_id": group_id,
        }

        score_key = f"{group_id}__score"
        questions[score_key] = {
            "type": "score",
            "instructions": (
                f"Rate how strongly the job posting matches the preference "
                f"'{case.preference_key}': {case.preference_guidance}. "
                "Prefer a numeric score whenever the posting provides any meaningful "
                "evidence; treat the job title and job location as primary evidence and "
                "do not let generic company boilerplate override a weak or conflicting "
                "title/location signal."
                f"{context_note}"
            ),
            "criteria": list(SCORE_CRITERIA),
        }
        question_map[score_key] = {
            "case_id": case.case_id,
            "preference_key": case.preference_key,
            "type": "score",
            "group_id": group_id,
        }

    return questions, question_map, group_ids


def build_decisions_request(
    batch: JobBatch,
    model: str,
) -> tuple[dict[str, Any], dict[str, dict[str, Any]]]:
    questions, question_map, group_ids = build_questions(batch)
    if batch.input_basis == SNIPPETS_BASIS:
        input_text = _snippets_input(batch, group_ids)
    else:
        input_text = _full_document_input(batch)
    body = {
        "model": model,
        "input": input_text,
        "questions": questions,
    }
    return body, question_map


def prompt_metadata(input_basis: str) -> dict[str, str]:
    contract = {
        "template_version": PROMPT_TEMPLATE_VERSION,
        "question_formulation": QUESTION_FORMULATION,
        "input_basis": input_basis,
        "score_criteria": list(SCORE_CRITERIA),
        "noul_criteria": NOUL_CRITERIA,
        "noul_instructions_version": "noul-gate-v1",
        "score_instructions_version": "score-rubric-v1",
    }
    return {
        "prompt_template_version": PROMPT_TEMPLATE_VERSION,
        "question_formulation": QUESTION_FORMULATION,
        "input_basis": input_basis,
        "system_prompt_sha256": _stable_hash(contract),
        "prompt_metadata_sha256": _stable_hash(contract),
    }
