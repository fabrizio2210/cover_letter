from __future__ import annotations

import json
import os
import time
from dataclasses import dataclass, field
from typing import Any, Callable, Optional

import httpx

from src.python.ai_scorer.decision_api.prompts import build_decisions_request
from src.python.ai_scorer.decision_api.types import JobBatch

DEFAULT_GEMINI_BASE_URL = "https://generativelanguage.googleapis.com"
DEFAULT_DECISIONS_PATH = "/v1beta/decisions"
DEFAULT_GEMINI_DECISION_MODEL = "gemini-decision-2"


class ProviderError(RuntimeError):
    pass


class MissingCredentialsError(ProviderError):
    pass


class ProviderHTTPError(ProviderError):
    def __init__(self, status_code: int, body: str):
        self.status_code = status_code
        self.body = body
        super().__init__(f"provider HTTP {status_code}: {body[:500]}")


@dataclass
class ProviderUsage:
    input_tokens: Optional[int] = None
    output_tokens: Optional[int] = None
    total_tokens: Optional[int] = None


@dataclass
class ProviderResponse:
    payload: Any
    raw_text: str
    usage: ProviderUsage = field(default_factory=ProviderUsage)
    latency_ms: float = 0.0
    request_body: dict = field(default_factory=dict)
    question_map: dict = field(default_factory=dict)


def _optional_int(value: Any) -> Optional[int]:
    if value is None or isinstance(value, bool):
        return None
    try:
        return int(value)
    except (TypeError, ValueError):
        return None


def _normalize_usage(metadata: Any) -> ProviderUsage:
    if not isinstance(metadata, dict):
        return ProviderUsage()
    input_tokens = _optional_int(metadata.get("total_input_tokens"))
    output_tokens = _optional_int(metadata.get("total_output_tokens"))
    total_tokens = _optional_int(metadata.get("total_tokens"))
    if total_tokens is None and input_tokens is not None and output_tokens is not None:
        total_tokens = input_tokens + output_tokens
    return ProviderUsage(
        input_tokens=input_tokens,
        output_tokens=output_tokens,
        total_tokens=total_tokens,
    )


def _is_retryable_status(status_code: int) -> bool:
    return status_code == 429 or 500 <= status_code <= 599


class GeminiDecisionsProvider:
    name = "gemini-decision"

    def __init__(
        self,
        model: str = DEFAULT_GEMINI_DECISION_MODEL,
        *,
        base_url: Optional[str] = None,
        decisions_path: Optional[str] = None,
        api_key: Optional[str] = None,
        timeout: float = 60.0,
        max_retries: int = 0,
        backoff_seconds: float = 1.0,
        client: Optional[httpx.Client] = None,
        sleep: Callable[[float], None] = time.sleep,
        before_request: Optional[Callable[[], None]] = None,
        on_usage: Optional[Callable[[ProviderUsage], None]] = None,
    ):
        self.model = str(model or "").strip()
        if self.model.startswith("models/"):
            self.model = self.model[len("models/"):]
        self.base_url = (
            base_url
            or os.environ.get("GEMINI_DECISION_BASE_URL", "")
            or DEFAULT_GEMINI_BASE_URL
        )
        self.decisions_path = (
            decisions_path
            or os.environ.get("GEMINI_DECISIONS_PATH", "")
            or DEFAULT_DECISIONS_PATH
        )
        self.api_key = api_key
        self.timeout = timeout
        self.max_retries = max_retries
        self.backoff_seconds = backoff_seconds
        self.client = client
        self._sleep = sleep
        self._before_request = before_request
        self._on_usage = on_usage

    def resolve_api_key(self) -> str:
        key = (
            self.api_key
            or os.environ.get("GEMINI_TOKEN", "")
            or os.environ.get("GEMINI_API_KEY", "")
        ).strip()
        if not key:
            raise MissingCredentialsError(
                "Gemini Decision credentials are required: set GEMINI_TOKEN "
                "(or GEMINI_API_KEY)"
            )
        return key

    def endpoint_url(self) -> str:
        return f"{self.base_url.rstrip('/')}/{self.decisions_path.lstrip('/')}"

    def build_request_with_map(
        self,
        batch: JobBatch,
    ) -> tuple[dict[str, Any], dict[str, dict[str, Any]]]:
        return build_decisions_request(batch, self.model)

    def build_request(self, batch: JobBatch) -> dict[str, Any]:
        request_body, _ = self.build_request_with_map(batch)
        return request_body

    def score_batch(self, batch: JobBatch) -> ProviderResponse:
        api_key = self.resolve_api_key()
        request_body, question_map = self.build_request_with_map(batch)
        headers = {
            "x-goog-api-key": api_key,
            "content-type": "application/json",
        }
        started = time.perf_counter()
        owns_client = self.client is None
        client = self.client or httpx.Client(timeout=self.timeout)
        attempts = max(0, int(self.max_retries)) + 1
        response: Optional[httpx.Response] = None
        try:
            for attempt in range(attempts):
                if self._before_request is not None:
                    self._before_request()
                try:
                    response = client.post(
                        self.endpoint_url(),
                        json=request_body,
                        headers=headers,
                        timeout=self.timeout,
                    )
                except httpx.HTTPError as exc:
                    if attempt + 1 >= attempts:
                        raise ProviderError(f"provider request failed: {exc}") from exc
                    self._sleep(self.backoff_seconds * (2 ** attempt))
                    continue
                if response.status_code >= 400:
                    error = ProviderHTTPError(response.status_code, response.text)
                    if (
                        _is_retryable_status(response.status_code)
                        and attempt + 1 < attempts
                    ):
                        self._sleep(self.backoff_seconds * (2 ** attempt))
                        continue
                    raise error
                break
        finally:
            if owns_client:
                client.close()
        if response is None:
            raise ProviderError("provider request failed without a response")
        latency_ms = (time.perf_counter() - started) * 1000.0
        try:
            data = response.json()
        except json.JSONDecodeError as exc:
            raise ProviderError(
                f"provider returned non-JSON body: {response.text[:500]}"
            ) from exc
        usage = _normalize_usage(data.get("usage") if isinstance(data, dict) else None)
        if self._on_usage is not None:
            self._on_usage(usage)
        return ProviderResponse(
            payload=data,
            raw_text=response.text,
            usage=usage,
            latency_ms=latency_ms,
            request_body=request_body,
            question_map=question_map,
        )


def build_provider(
    provider_name: str,
    model: str,
    **kwargs: Any,
) -> GeminiDecisionsProvider:
    if provider_name in {"gemini-decision", "gemini-decisions"}:
        return GeminiDecisionsProvider(model, **kwargs)
    raise ValueError(
        f"Unsupported decision model provider: {provider_name} "
        "(only gemini-decision is supported)"
    )
