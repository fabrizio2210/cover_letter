from __future__ import annotations

import logging
import re
import time
from pathlib import Path
from typing import Protocol, Sequence

from src.python.common.observability import histogram
from src.python.web_crawler.config import CrawlerConfig

logger = logging.getLogger(__name__)

onnxBatchLatency = histogram(
    "coverletter_heuristic_careers_onnx_batch_seconds",
    "Latency of a batched cross-encoder forward pass.",
)

FIXED_QUERY = "company careers page open job positions hiring work with us"
MAX_SEQUENCE_LENGTH = 64


class LinkScorer(Protocol):
    def score_batch(self, candidates: Sequence[str]) -> list[float]: ...


class HeuristicModelError(RuntimeError):
    pass


def validate_model_artifacts(model_dir: str | Path) -> tuple[Path, Path]:
    directory = Path(model_dir)
    model_path = directory / "model.onnx"
    tokenizer_path = directory / "tokenizer.json"
    if not directory.is_dir():
        raise HeuristicModelError(f"heuristic model directory does not exist: {directory}")
    if not model_path.is_file() or model_path.stat().st_size == 0:
        raise HeuristicModelError(f"missing or empty ONNX model: {model_path}")
    if not tokenizer_path.is_file() or tokenizer_path.stat().st_size == 0:
        raise HeuristicModelError(f"missing or empty tokenizer: {tokenizer_path}")
    for path in (model_path, tokenizer_path):
        try:
            with path.open("rb") as handle:
                handle.read(1)
        except OSError as exc:
            raise HeuristicModelError(f"unreadable heuristic model artifact {path}: {exc}") from exc
    return model_path, tokenizer_path


class OnnxCrossEncoderScorer:
    """CPU cross-encoder using ONNX Runtime and the Rust tokenizer only."""

    def __init__(self, model_dir: str, *, max_length: int = MAX_SEQUENCE_LENGTH):
        model_path, tokenizer_path = validate_model_artifacts(model_dir)
        try:
            import numpy as np
            import onnxruntime as ort
            from tokenizers import Tokenizer
        except ImportError as exc:  # pragma: no cover - startup dependency check
            raise HeuristicModelError(
                "onnxruntime, tokenizers and numpy are required when HEURISTIC_TEST_MODE=0"
            ) from exc

        self._np = np
        self._max_length = max_length
        try:
            self._tokenizer = Tokenizer.from_file(str(tokenizer_path))
            self._tokenizer.enable_truncation(max_length=max_length)
            self._tokenizer.enable_padding()
            self._session = ort.InferenceSession(
                str(model_path), providers=["CPUExecutionProvider"]
            )
        except Exception as exc:
            raise HeuristicModelError(f"failed to initialize heuristic model: {exc}") from exc
        self._input_names = {item.name for item in self._session.get_inputs()}

    def score_batch(self, candidates: Sequence[str]) -> list[float]:
        if not candidates:
            return []
        pairs = [(FIXED_QUERY, candidate) for candidate in candidates]
        encodings = self._tokenizer.encode_batch(pairs)
        input_ids = self._np.asarray([item.ids for item in encodings], dtype=self._np.int64)
        attention_mask = self._np.asarray(
            [item.attention_mask for item in encodings], dtype=self._np.int64
        )
        feeds = {}
        if "input_ids" in self._input_names:
            feeds["input_ids"] = input_ids
        if "attention_mask" in self._input_names:
            feeds["attention_mask"] = attention_mask
        if "token_type_ids" in self._input_names:
            feeds["token_type_ids"] = self._np.asarray(
                [item.type_ids for item in encodings], dtype=self._np.int64
            )
        inference_started = time.perf_counter()
        outputs = self._session.run(None, feeds)
        onnxBatchLatency.observe(time.perf_counter() - inference_started)
        logits = self._np.asarray(outputs[0])
        if logits.ndim == 0:
            logits = logits.reshape(1)
        elif logits.ndim > 1:
            logits = logits.reshape(logits.shape[0], -1)[:, 0]
        if len(logits) != len(candidates):
            raise HeuristicModelError(
                f"model returned {len(logits)} scores for {len(candidates)} candidates"
            )
        return [float(value) for value in logits]


class LexicalTestScorer:
    """Deterministic scorer used with HEURISTIC_TEST_MODE=1."""

    _POSITIVE = re.compile(
        r"\b(careers?|jobs?|join|work with us|open positions?|open roles?|hiring|"
        r"life at|come build|opportunities|apply)\b",
        re.IGNORECASE,
    )
    _STRONG = re.compile(
        r"\b(careers?|jobs?|join us|work with us|open positions?|open roles?|hiring)\b",
        re.IGNORECASE,
    )
    _NEGATIVE = re.compile(
        r"\b(privacy|terms|login|sign in|pricing|blog|news|press|docs|status)\b",
        re.IGNORECASE,
    )

    def score_batch(self, candidates: Sequence[str]) -> list[float]:
        scores: list[float] = []
        for candidate in candidates:
            score = 0.0
            score += 0.35 * len(self._POSITIVE.findall(candidate))
            score += 0.8 * len(self._STRONG.findall(candidate))
            if self._NEGATIVE.search(candidate):
                score -= 1.5
            if "| nav |" in candidate or "| header |" in candidate or "| footer |" in candidate:
                score += 0.1
            scores.append(round(score, 6))
        return scores


def build_link_scorer(config: CrawlerConfig) -> LinkScorer:
    if config.heuristic_test_mode:
        logger.info("enrichment_heuristic_careers: using deterministic lexical test scorer")
        return LexicalTestScorer()
    return OnnxCrossEncoderScorer(config.heuristic_model_dir)
