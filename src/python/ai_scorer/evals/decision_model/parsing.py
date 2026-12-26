from __future__ import annotations

import math
from dataclasses import dataclass
from typing import Any, Optional

CANONICAL_LABELS = ("0", "1", "2", "3", "4", "5", "na")
NUMERIC_LABELS = ("0", "1", "2", "3", "4", "5")


@dataclass
class ParsedPrediction:
    preference_key: str
    label: Optional[str]
    score: Optional[int]
    score_available: Optional[bool]
    distribution: Optional[dict[str, float]]
    valid: bool
    invalid_reason: Optional[str] = None
    noul_confidence: Optional[float] = None
    score_mean: Optional[float] = None
    score_confidence: Optional[float] = None


def normalize_distribution(raw: Any, expected_keys: tuple[str, ...]) -> dict[str, float]:
    if isinstance(raw, list):
        if len(raw) != len(expected_keys):
            raise ValueError(
                f"expected {len(expected_keys)} probabilities, got {len(raw)}"
            )
        mapping = dict(zip(expected_keys, raw))
    elif isinstance(raw, dict):
        mapping = {}
        for key, value in raw.items():
            lowered = str(key).strip().lower()
            if lowered in expected_keys:
                if lowered in mapping:
                    raise ValueError(f"duplicate probability key {lowered!r}")
                mapping[lowered] = value
    else:
        raise ValueError("probabilities must be an object or list")

    values: dict[str, float] = {}
    for key in expected_keys:
        if key not in mapping:
            values[key] = 0.0
            continue
        value = mapping[key]
        if isinstance(value, bool) or not isinstance(value, (int, float)):
            raise ValueError(f"probability {key!r} is not numeric")
        numeric = float(value)
        if not math.isfinite(numeric) or numeric < 0:
            raise ValueError(f"probability {key!r} must be finite and non-negative")
        values[key] = numeric
    total = sum(values.values())
    if total <= 0:
        raise ValueError("probability mass must be positive")
    return {key: values[key] / total for key in expected_keys}


def _finite_number(value: Any, name: str) -> float:
    if isinstance(value, bool) or not isinstance(value, (int, float)):
        raise ValueError(f"{name} must be numeric")
    numeric = float(value)
    if not math.isfinite(numeric):
        raise ValueError(f"{name} must be finite")
    return numeric


def _optional_number(value: Any) -> Optional[float]:
    if value is None or isinstance(value, bool) or not isinstance(value, (int, float)):
        return None
    numeric = float(value)
    if not math.isfinite(numeric):
        return None
    return numeric


def validate_na_threshold(na_threshold: float) -> float:
    if isinstance(na_threshold, bool) or not isinstance(na_threshold, (int, float)):
        raise ValueError("na_threshold must be numeric")
    threshold = float(na_threshold)
    if not math.isfinite(threshold) or threshold < 0.0 or threshold > 1.0:
        raise ValueError("na_threshold must be between 0 and 1")
    return threshold


def decode_noul_score_distribution(
    distribution: dict[str, float],
    na_threshold: float = 0.5,
) -> tuple[str, Optional[int], bool]:
    threshold = validate_na_threshold(na_threshold)
    if not isinstance(distribution, dict):
        raise ValueError("distribution must be an object")
    values: dict[str, float] = {}
    for key in CANONICAL_LABELS:
        if key not in distribution:
            raise ValueError(f"distribution is missing class {key!r}")
        value = distribution[key]
        if isinstance(value, bool) or not isinstance(value, (int, float)):
            raise ValueError(f"class {key!r} probability is not numeric")
        numeric = float(value)
        if not math.isfinite(numeric) or numeric < 0.0:
            raise ValueError(
                f"class {key!r} probability must be finite and non-negative"
            )
        values[key] = numeric
    if values["na"] >= threshold:
        return "na", None, False
    numeric_label = max(NUMERIC_LABELS, key=lambda key: values[key])
    return numeric_label, int(numeric_label), True


def _noul_probability(answer: Any) -> float:
    if isinstance(answer, (bool, int, float)) and not isinstance(answer, bool):
        probability = _finite_number(answer, "noul")
    elif isinstance(answer, bool):
        probability = 1.0 if answer else 0.0
    elif isinstance(answer, dict):
        answer_type = answer.get("type")
        if answer_type is not None and answer_type != "noul":
            raise ValueError(f"expected type 'noul', got {answer_type!r}")
        if answer.get("noul") is not None:
            probability = _finite_number(answer["noul"], "noul")
        elif answer.get("confidence") is not None:
            probability = _finite_number(answer["confidence"], "confidence")
        else:
            raise ValueError("missing noul probability")
    else:
        raise ValueError("noul answer must be an object")
    if probability < 0.0 or probability > 1.0:
        raise ValueError("noul probability must be between 0 and 1")
    return probability


def _score_distribution(answer: Any) -> tuple[dict[str, float], Optional[float], Optional[float]]:
    if not isinstance(answer, dict):
        raise ValueError("score answer must be an object")
    answer_type = answer.get("type")
    if answer_type is not None and answer_type != "score":
        raise ValueError(f"expected type 'score', got {answer_type!r}")
    raw = answer.get("probabilities")
    if raw is None:
        raw = answer.get("distribution")
    if raw is None:
        raise ValueError("missing score probabilities")
    distribution = normalize_distribution(raw, NUMERIC_LABELS)
    score_mean = _optional_number(answer.get("score"))
    confidence = _optional_number(answer.get("confidence"))
    return distribution, score_mean, confidence


def parse_decisions_response(
    payload: Any,
    question_map: dict[str, dict[str, Any]],
    na_threshold: float = 0.5,
) -> dict[str, ParsedPrediction]:
    threshold = validate_na_threshold(na_threshold)
    case_questions: dict[str, dict[str, Any]] = {}
    for question_key, meta in question_map.items():
        case_id = str(meta.get("case_id", ""))
        entry = case_questions.setdefault(
            case_id,
            {
                "preference_key": str(meta.get("preference_key", "")),
                "noul": None,
                "score": None,
            },
        )
        question_type = meta.get("type")
        if question_type in {"noul", "score"}:
            entry[question_type] = question_key

    answers = payload.get("answers") if isinstance(payload, dict) else None
    if not isinstance(answers, dict):
        return {
            case_id: ParsedPrediction(
                entry["preference_key"],
                None,
                None,
                None,
                None,
                False,
                "invalid_response_payload",
            )
            for case_id, entry in case_questions.items()
        }

    output: dict[str, ParsedPrediction] = {}
    for case_id, entry in case_questions.items():
        preference_key = entry["preference_key"]
        noul_key = entry["noul"]
        score_key = entry["score"]
        if noul_key is None or score_key is None:
            output[case_id] = ParsedPrediction(
                preference_key,
                None,
                None,
                None,
                None,
                False,
                "incomplete_question_map",
            )
            continue
        noul_answer = answers.get(noul_key)
        if not isinstance(noul_answer, dict):
            output[case_id] = ParsedPrediction(
                preference_key,
                None,
                None,
                None,
                None,
                False,
                f"missing_noul_answer: {noul_key}",
            )
            continue
        try:
            noul_probability = _noul_probability(noul_answer)
        except ValueError as exc:
            output[case_id] = ParsedPrediction(
                preference_key,
                None,
                None,
                None,
                None,
                False,
                f"invalid_noul_answer: {exc}",
            )
            continue

        score_answer = answers.get(score_key)
        if not isinstance(score_answer, dict):
            output[case_id] = ParsedPrediction(
                preference_key,
                None,
                None,
                None,
                None,
                False,
                f"missing_score_answer: {score_key}",
            )
            continue
        try:
            score_distribution, score_mean, score_confidence = _score_distribution(score_answer)
        except ValueError as exc:
            output[case_id] = ParsedPrediction(
                preference_key,
                None,
                None,
                None,
                None,
                False,
                f"invalid_score_answer: {exc}",
            )
            continue

        p_na = 1.0 - noul_probability
        distribution = {
            key: (1.0 - p_na) * score_distribution[key] for key in NUMERIC_LABELS
        }
        distribution["na"] = p_na
        label, score, available = decode_noul_score_distribution(
            distribution,
            na_threshold=threshold,
        )
        output[case_id] = ParsedPrediction(
            preference_key=preference_key,
            label=label,
            score=score,
            score_available=available,
            distribution=distribution,
            valid=True,
            invalid_reason=None,
            noul_confidence=_optional_number(noul_answer.get("confidence")),
            score_mean=score_mean,
            score_confidence=score_confidence,
        )
    return output
