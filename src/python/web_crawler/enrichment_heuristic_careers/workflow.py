from __future__ import annotations

import heapq
import logging
import time
from dataclasses import dataclass, replace
from datetime import datetime, timedelta, timezone
from socket import timeout as SocketTimeout
from typing import Callable
from urllib.parse import urlsplit

import requests
from bson import ObjectId
from bson.errors import InvalidId
from urllib3.exceptions import NameResolutionError

from src.python.web_crawler import safe_http
from src.python.web_crawler.config import CrawlerConfig
from src.python.web_crawler.enrichment_heuristic_careers.link_extractor import (
    LinkCandidate,
    canonicalize_url,
    extract_link_candidates,
    extract_page_signals,
    is_probable_js_shell,
    looks_like_careers_page,
    normalize_domain,
)
from src.python.web_crawler.enrichment_heuristic_careers.link_scorer import LinkScorer
from src.python.web_crawler.safe_http import SSRFBlockedError, URLResolutionError
from src.python.web_crawler.sources.ats_detector import (
    ATSReference,
    inspect_html_for_ats,
    is_known_ats_host,
    provider_from_url,
)
from src.python.web_crawler.sources.ats_slug_resolver import resolve_direct_slug

logger = logging.getLogger(__name__)

WORKFLOW_ID = "enrichment_heuristic_careers"
_TERMINAL_FAILURE_FIELD = "enrichment_ats_enrichment_terminal_failure"
_HEURISTIC_FIELD = "heuristic_careers_enrichment"
_DEPTH_PENALTY = 0.05
_SEED_SCORE = 1.0


@dataclass(slots=True)
class HeuristicCrawlResult:
    status: str
    discovered_careers_url: str = ""
    detected_vendor: str = ""
    has_job_posting_jsonld: bool = False
    needs_js_rendering: bool = False
    confidence_score: float = 0.0
    pages_visited: int = 0
    ats_provider: str = ""
    ats_slug: str = ""
    terminal_failure_type: str = ""
    terminal_url: str = ""
    terminal_message: str = ""


@dataclass(slots=True)
class HeuristicEnrichmentResult:
    outcome: str
    company_id: str
    skipped: bool = False
    pages_visited: int = 0
    ats_provider: str = ""
    ats_slug: str = ""
    discovered_careers_url: str = ""
    error: str = ""


def _utc_now() -> datetime:
    return datetime.now(timezone.utc)


def _as_utc(value) -> datetime | None:
    if isinstance(value, datetime):
        return value if value.tzinfo is not None else value.replace(tzinfo=timezone.utc)
    if isinstance(value, str) and value.strip():
        try:
            parsed = datetime.fromisoformat(value.replace("Z", "+00:00"))
        except ValueError:
            return None
        return parsed if parsed.tzinfo is not None else parsed.replace(tzinfo=timezone.utc)
    return None


def _is_timeout(exc: BaseException) -> bool:
    if isinstance(exc, (requests.Timeout, TimeoutError, SocketTimeout)):
        return True
    current: BaseException | None = exc
    seen: set[int] = set()
    while current is not None and id(current) not in seen:
        seen.add(id(current))
        if isinstance(current, (requests.Timeout, TimeoutError, SocketTimeout)):
            return True
        current = current.__cause__ or current.__context__
    return "timed out" in str(exc).casefold()


def _is_dns_resolution(exc: BaseException) -> bool:
    if isinstance(exc, (NameResolutionError, URLResolutionError)):
        return True
    current: BaseException | None = exc
    seen: set[int] = set()
    while current is not None and id(current) not in seen:
        seen.add(id(current))
        if isinstance(current, NameResolutionError):
            return True
        current = current.__cause__ or current.__context__
    message = str(exc).casefold()
    return "failed to resolve" in message or "name or service not known" in message


def _seed_urls(company_doc: dict) -> tuple[list[str], str]:
    domains: list[str] = []
    urls: list[str] = []
    for source in company_doc.get("discovery_sources") or []:
        if not isinstance(source, dict):
            continue
        domain = normalize_domain(str(source.get("domain") or ""))
        if domain:
            domains.append(domain)
        for key in ("careers_url", "source_url"):
            value = str(source.get(key) or "").strip()
            if value:
                canonical = canonicalize_url(value)
                if canonical:
                    urls.append(canonical)
    for key in ("domain", "website"):
        domain = normalize_domain(str(company_doc.get(key) or ""))
        if domain:
            domains.append(domain)
    for key in ("careers_url", "source_url"):
        value = str(company_doc.get(key) or "").strip()
        if value:
            canonical = canonicalize_url(value)
            if canonical:
                urls.append(canonical)

    company_domain = domains[0] if domains else ""
    seeds: list[str] = []
    if company_domain:
        root = canonicalize_url(f"https://{company_domain}/")
        if root:
            seeds.append(root)
    seeds.extend(urls)

    deduped: list[str] = []
    seen: set[str] = set()
    for url in seeds:
        if url not in seen:
            seen.add(url)
            deduped.append(url)
    if not company_domain and deduped:
        company_domain = normalize_domain(urlsplit(deduped[0]).netloc)
    return deduped, company_domain


def _is_root_seed(url: str, seeds: list[str]) -> bool:
    return bool(seeds) and url == seeds[0] and (urlsplit(url).path or "/") == "/"


def _is_html_response(response) -> bool:
    content_type = str(response.headers.get("Content-Type") or "").casefold()
    return "text/html" in content_type or "application/xhtml+xml" in content_type


def _is_company_host(url: str, company_domain: str) -> bool:
    host = (urlsplit(url).hostname or "").casefold()
    return bool(host and company_domain and (
        host == company_domain or host.endswith(f".{company_domain}")
    ))


def _eligible_for_page_outcome(url: str, company_domain: str) -> bool:
    return _is_company_host(url, company_domain) or is_known_ats_host(url)


def _request_config_for_remaining(config: CrawlerConfig, remaining: float) -> CrawlerConfig:
    return replace(
        config,
        http_timeout_seconds=min(float(config.http_timeout_seconds), max(0.1, remaining)),
        http_connect_timeout_seconds=min(
            float(config.http_connect_timeout_seconds), max(0.1, remaining)
        ),
    )


def _candidate_confidence(
    *,
    depth: int,
    signals,
    incoming_score: float,
    has_jsonld: bool,
    unsupported_vendors: set[str],
    score_threshold: float,
) -> float | None:
    if depth < 1 and not has_jsonld:
        return None
    qualifies = False
    confidence = max(0.0, float(incoming_score))
    if unsupported_vendors:
        qualifies = True
        confidence = max(confidence, 1.0)
    if has_jsonld:
        qualifies = True
        confidence = max(confidence, 2.0)
    if looks_like_careers_page(signals) and incoming_score >= score_threshold:
        qualifies = True
        confidence = max(confidence, 0.5)
    return confidence if qualifies else None


def run_heuristic_crawl(
    company_doc: dict,
    config: CrawlerConfig,
    scorer: LinkScorer,
    *,
    session: requests.Session | None = None,
    now: Callable[[], datetime] = _utc_now,
    monotonic: Callable[[], float] = time.monotonic,
    sleep: Callable[[float], None] = time.sleep,
) -> HeuristicCrawlResult:
    seeds, company_domain = _seed_urls(company_doc)
    if not seeds:
        return HeuristicCrawlResult(status="not_found")

    owned_session = session is None
    if session is None:
        session = requests.Session()
        session.headers.update({"User-Agent": config.user_agent})

    started = monotonic()
    deadline = started + max(0, config.heuristic_per_company_timeout_seconds)
    frontier: list[tuple[float, int, int, str, float, bool]] = []
    visited: set[str] = set(seeds)
    insertion_order = 0
    for seed in seeds:
        heapq.heappush(
            frontier,
            (
                -_SEED_SCORE,
                0,
                insertion_order,
                seed,
                _SEED_SCORE,
                _eligible_for_page_outcome(seed, company_domain),
            ),
        )
        insertion_order += 1

    pages_visited = 0
    needs_js_shell = False
    has_jsonld_ever = False
    best_candidate: tuple[float, str, str, bool] | None = None
    observed_vendors: set[str] = set()
    last_request_by_host: dict[str, float] = {}

    try:
        while frontier and pages_visited < config.heuristic_max_pages_per_company:
            if monotonic() >= deadline:
                break
            _priority, depth, _order, url, incoming_score, page_eligible = heapq.heappop(
                frontier
            )
            if depth > config.heuristic_max_depth:
                continue

            host = urlsplit(url).netloc.casefold()
            previous = last_request_by_host.get(host)
            if previous is not None and config.base_delay_ms > 0:
                delay = config.base_delay_ms / 1000.0 - (monotonic() - previous)
                if delay > 0:
                    sleep(min(delay, max(0.0, deadline - monotonic())))
            if monotonic() >= deadline:
                break

            pages_visited += 1
            last_request_by_host[host] = monotonic()
            remaining = max(0.1, deadline - monotonic())
            try:
                response = safe_http.safe_get(
                    session, url, _request_config_for_remaining(config, remaining)
                )
            except SSRFBlockedError as exc:
                logger.debug("heuristic crawl skipped SSRF-blocked URL %s: %s", url, exc)
                continue
            except requests.RequestException as exc:
                if _is_dns_resolution(exc) or _is_timeout(exc):
                    if depth == 0 and _is_root_seed(url, seeds):
                        failure_type = "dns_resolution" if _is_dns_resolution(exc) else "timeout"
                        return HeuristicCrawlResult(
                            status="terminal_failure",
                            pages_visited=pages_visited,
                            terminal_failure_type=failure_type,
                            terminal_url=url,
                            terminal_message=str(exc),
                        )
                logger.debug("heuristic crawl skipped failed URL %s: %s", url, exc)
                continue

            if response.status_code >= 400:
                continue

            final_url = canonicalize_url(response.url or url) or url
            visited.add(final_url)
            if not _is_html_response(response):
                continue

            html = response.text or ""
            final_provider = provider_from_url(final_url)
            page_analysis = inspect_html_for_ats(html, final_url)
            has_jsonld_ever = has_jsonld_ever or page_analysis.has_job_posting_jsonld
            observed_vendors.update(page_analysis.unsupported_vendors)

            references: list[ATSReference] = []
            if final_provider:
                references.append(
                    ATSReference(
                        provider=final_provider,
                        board_url=final_url,
                        source="redirect",
                        evidence=final_url,
                    )
                )
            references.extend(page_analysis.supported)
            for reference in references:
                if monotonic() >= deadline:
                    break
                try:
                    slug = resolve_direct_slug(
                        reference.provider,
                        config,
                        board_url=reference.board_url,
                        session=session,
                    )
                except Exception as exc:
                    logger.debug(
                        "heuristic crawl ATS slug validation failed for %s: %s",
                        reference.board_url,
                        exc,
                    )
                    slug = None
                if slug:
                    return HeuristicCrawlResult(
                        status="ats_found",
                        discovered_careers_url=reference.board_url or final_url,
                        detected_vendor=reference.provider,
                        has_job_posting_jsonld=has_jsonld_ever,
                        needs_js_rendering=False,
                        confidence_score=max(0.0, float(incoming_score)),
                        pages_visited=pages_visited,
                        ats_provider=reference.provider,
                        ats_slug=slug,
                    )

            signals = extract_page_signals(html, final_url)
            if page_eligible and depth == 0 and is_probable_js_shell(signals):
                needs_js_shell = True

            confidence = (
                _candidate_confidence(
                    depth=depth,
                    signals=signals,
                    incoming_score=incoming_score,
                    has_jsonld=page_analysis.has_job_posting_jsonld,
                    unsupported_vendors=page_analysis.unsupported_vendors,
                    score_threshold=config.heuristic_score_threshold,
                )
                if page_eligible
                else None
            )
            if confidence is not None:
                vendor = sorted(page_analysis.unsupported_vendors)[0] if page_analysis.unsupported_vendors else ""
                if best_candidate is None or confidence > best_candidate[0]:
                    best_candidate = (
                        confidence,
                        final_url,
                        vendor,
                        page_analysis.has_job_posting_jsonld,
                    )

            if depth >= config.heuristic_max_depth:
                continue
            candidates: list[LinkCandidate] = extract_link_candidates(
                html,
                final_url,
                company_domain,
                max_candidates=config.heuristic_max_candidates_per_page,
                allow_strong_external=page_eligible,
            )
            candidates = [
                candidate for candidate in candidates if candidate.url not in visited
            ]
            if not candidates:
                continue
            scores = scorer.score_batch([candidate.candidate_text for candidate in candidates])
            if len(scores) != len(candidates):
                raise RuntimeError("link scorer returned an unexpected number of scores")
            for candidate, score in zip(candidates, scores):
                raw_score = float(score)
                if raw_score < config.heuristic_score_threshold:
                    continue
                next_depth = depth + 1
                effective = raw_score - _DEPTH_PENALTY * next_depth
                next_eligible = page_eligible or _eligible_for_page_outcome(
                    candidate.url, company_domain
                )
                heapq.heappush(
                    frontier,
                    (
                        -effective,
                        next_depth,
                        insertion_order,
                        candidate.url,
                        raw_score,
                        next_eligible,
                    ),
                )
                insertion_order += 1

        if best_candidate is not None:
            confidence, careers_url, vendor, has_jsonld = best_candidate
            return HeuristicCrawlResult(
                status="non_ats_careers_found",
                discovered_careers_url=careers_url,
                detected_vendor=vendor,
                has_job_posting_jsonld=has_jsonld_ever or has_jsonld,
                needs_js_rendering=needs_js_shell,
                confidence_score=confidence,
                pages_visited=pages_visited,
            )
        if needs_js_shell:
            return HeuristicCrawlResult(
                status="js_shell",
                detected_vendor=sorted(observed_vendors)[0] if observed_vendors else "",
                has_job_posting_jsonld=has_jsonld_ever,
                needs_js_rendering=True,
                pages_visited=pages_visited,
            )
        return HeuristicCrawlResult(
            status="not_found",
            detected_vendor=sorted(observed_vendors)[0] if observed_vendors else "",
            has_job_posting_jsonld=has_jsonld_ever,
            pages_visited=pages_visited,
        )
    finally:
        if owned_session:
            session.close()


def _ats_absent_filter(company_object_id: ObjectId) -> dict:
    return {
        "_id": company_object_id,
        "$and": [
            {"$or": [{"ats_provider": {"$in": [None, ""]}}, {"ats_provider": {"$exists": False}}]},
            {"$or": [{"ats_slug": {"$in": [None, ""]}}, {"ats_slug": {"$exists": False}}]},
        ],
    }


def _persist_result(
    collection,
    company_object_id: ObjectId,
    result: HeuristicCrawlResult,
    now: Callable[[], datetime],
    cooldown_days: int,
) -> bool:
    checked_at = now()
    if result.status == "terminal_failure":
        collection.update_one(
            {"_id": company_object_id},
            {
                "$set": {
                    _TERMINAL_FAILURE_FIELD: {
                        "failure_type": result.terminal_failure_type,
                        "failed_at": checked_at,
                        "last_url": result.terminal_url,
                        "message": result.terminal_message,
                    }
                }
            },
        )
        return True

    metadata = {
        "status": result.status,
        "discovered_careers_url": result.discovered_careers_url,
        "detected_vendor": result.detected_vendor,
        "has_job_posting_jsonld": bool(result.has_job_posting_jsonld),
        "needs_js_rendering": bool(result.needs_js_rendering),
        "confidence_score": float(result.confidence_score),
        "pages_visited": int(result.pages_visited),
        "checked_at": checked_at,
        "next_retry_at": None
        if result.status == "ats_found"
        else checked_at + timedelta(days=cooldown_days),
    }
    update: dict = {"$set": {_HEURISTIC_FIELD: metadata}}
    if result.status == "ats_found":
        update["$set"]["ats_provider"] = result.ats_provider
        update["$set"]["ats_slug"] = result.ats_slug
    write = collection.update_one(_ats_absent_filter(company_object_id), update)
    return bool(getattr(write, "matched_count", 1))


def run_enrichment_heuristic_careers(
    database,
    config: CrawlerConfig,
    company_id: str,
    *,
    scorer: LinkScorer | None = None,
    session: requests.Session | None = None,
    now: Callable[[], datetime] = _utc_now,
) -> HeuristicEnrichmentResult:
    companies = database["companies"]
    try:
        company_object_id = ObjectId(company_id)
    except (InvalidId, TypeError):
        return HeuristicEnrichmentResult(
            outcome="skipped", company_id=company_id, skipped=True, error="invalid company id"
        )

    company_doc = companies.find_one({"_id": company_object_id})
    if not company_doc:
        return HeuristicEnrichmentResult(
            outcome="skipped", company_id=company_id, skipped=True, error="company not found"
        )
    if str(company_doc.get("ats_provider") or "").strip() and str(
        company_doc.get("ats_slug") or ""
    ).strip():
        return HeuristicEnrichmentResult(
            outcome="skipped", company_id=company_id, skipped=True
        )
    if _TERMINAL_FAILURE_FIELD in company_doc:
        return HeuristicEnrichmentResult(
            outcome="skipped", company_id=company_id, skipped=True
        )
    prior = company_doc.get(_HEURISTIC_FIELD) or {}
    next_retry_at = _as_utc(prior.get("next_retry_at")) if isinstance(prior, dict) else None
    if next_retry_at is not None and next_retry_at > _as_utc(now()):
        return HeuristicEnrichmentResult(
            outcome="skipped", company_id=company_id, skipped=True
        )

    if scorer is None:
        from src.python.web_crawler.enrichment_heuristic_careers.link_scorer import (
            build_link_scorer,
        )

        scorer = build_link_scorer(config)

    crawl = run_heuristic_crawl(
        company_doc, config, scorer, session=session, now=now
    )
    persisted = _persist_result(
        companies,
        company_object_id,
        crawl,
        now,
        config.heuristic_retry_cooldown_days,
    )
    if crawl.status == "terminal_failure":
        return HeuristicEnrichmentResult(
            outcome="terminal_failure",
            company_id=company_id,
            skipped=not persisted,
            pages_visited=crawl.pages_visited,
        )
    if not persisted:
        return HeuristicEnrichmentResult(
            outcome="skipped",
            company_id=company_id,
            skipped=True,
            pages_visited=crawl.pages_visited,
        )
    return HeuristicEnrichmentResult(
        outcome=crawl.status,
        company_id=company_id,
        pages_visited=crawl.pages_visited,
        ats_provider=crawl.ats_provider,
        ats_slug=crawl.ats_slug,
        discovered_careers_url=crawl.discovered_careers_url,
    )
