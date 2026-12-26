from __future__ import annotations

from dataclasses import dataclass
from typing import Any, Optional


@dataclass
class Pricing:
    input_usd_per_1m: Optional[float] = None
    output_usd_per_1m: Optional[float] = None
    usd_per_request: Optional[float] = None

    def configured(self) -> bool:
        return any(
            value is not None
            for value in (self.input_usd_per_1m, self.output_usd_per_1m, self.usd_per_request)
        )

    def to_dict(self) -> dict[str, Any]:
        return {
            "input_usd_per_1m": self.input_usd_per_1m,
            "output_usd_per_1m": self.output_usd_per_1m,
            "usd_per_request": self.usd_per_request,
        }


def compute_cost(
    pricing: Pricing,
    *,
    input_tokens: Optional[int],
    output_tokens: Optional[int],
    requests: int,
) -> Optional[float]:
    if not pricing.configured():
        return None
    total = 0.0
    if pricing.usd_per_request is not None:
        total += pricing.usd_per_request * max(0, requests)
    if pricing.input_usd_per_1m is not None:
        if input_tokens is None:
            return None
        total += (input_tokens / 1_000_000.0) * pricing.input_usd_per_1m
    if pricing.output_usd_per_1m is not None:
        if output_tokens is None:
            return None
        total += (output_tokens / 1_000_000.0) * pricing.output_usd_per_1m
    return total


def build_cost_report(
    pricing: Pricing,
    *,
    input_tokens: Optional[int],
    output_tokens: Optional[int],
    requests: int,
    jobs: int,
    preferences: int,
    target_preferences_per_job: float,
) -> dict[str, Any]:
    total_cost = compute_cost(
        pricing,
        input_tokens=input_tokens,
        output_tokens=output_tokens,
        requests=requests,
    )
    observed_preferences_per_job = (preferences / jobs) if jobs else 0.0
    cost_per_1000_observed = (
        (total_cost / jobs) * 1000.0
        if total_cost is not None and jobs > 0
        else None
    )
    cost_per_1000_target = (
        (total_cost / preferences) * target_preferences_per_job * 1000.0
        if total_cost is not None and preferences > 0
        else None
    )
    warnings = []
    if not pricing.configured():
        warnings.append(
            "No token pricing flags provided; USD cost fields are null."
        )
    elif total_cost is None:
        warnings.append(
            "Pricing configured but API token usage was unavailable; USD cost fields are null."
        )
    return {
        "pricing": pricing.to_dict(),
        "total_cost_usd": total_cost,
        "observed_preferences_per_job": observed_preferences_per_job,
        "cost_per_1000_jobs_observed": cost_per_1000_observed,
        "target_preferences_per_job": target_preferences_per_job,
        "cost_per_1000_jobs_target": cost_per_1000_target,
        "warnings": warnings,
    }
