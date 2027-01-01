from __future__ import annotations

import json
import logging
import re
import time
from dataclasses import dataclass, field
from socket import timeout as SocketTimeout
from urllib.parse import urljoin, urlparse

import requests
from bs4 import BeautifulSoup
from urllib3.exceptions import NameResolutionError

from src.python.web_crawler.config import CrawlerConfig
from src.python.web_crawler.safe_http import SSRFBlockedError, safe_get

logger = logging.getLogger(__name__)

ATS_PROVIDERS = ("greenhouse", "lever", "ashby")
_PROVIDER_PRECEDENCE = {"greenhouse": 0, "lever": 1, "ashby": 2}
_TRANSIENT_STATUS_CODES = {429, 500, 502, 503, 504}
_HOST_UNAVAILABLE_STATUS_CODES = {500, 502, 503, 504}


@dataclass(slots=True)
class ATSDetectionResult:
    provider: str
    board_url: str | None = None
    checked_url: str | None = None


@dataclass(slots=True)
class ATSRequestFailure(Exception):
    failure_type: str
    url: str
    message: str

    def __str__(self) -> str:
        return self.message


def _delay_seconds(config: CrawlerConfig, attempt: int) -> float:
    base_seconds = max(config.base_delay_ms, 0) / 1000.0
    max_seconds = max(config.max_delay_ms, 0) / 1000.0
    return min(base_seconds * attempt, max_seconds if max_seconds > 0 else base_seconds * attempt)


@dataclass(slots=True)
class ATSReference:
    provider: str
    board_url: str | None = None
    source: str = "url"
    evidence: str = ""


@dataclass(slots=True)
class PageATSAnalysis:
    supported: list[ATSReference] = field(default_factory=list)
    signatures: set[str] = field(default_factory=set)
    unsupported_vendors: set[str] = field(default_factory=set)
    has_job_posting_jsonld: bool = False


_UNSUPPORTED_VENDOR_HOSTS: dict[str, tuple[str, ...]] = {
    "workable": ("workable.com",),
    "personio": ("personio.de", "personio.com"),
    "workday": ("myworkdayjobs.com", "workday.com"),
    "bamboohr": ("bamboohr.com", "bamboohr.co.uk"),
    "recruitee": ("recruitee.com",),
    "smartrecruiters": ("smartrecruiters.com",),
    "teamtailor": ("teamtailor.com",),
    "rippling": ("rippling.com",),
    "gem": ("gem.com", "jobs.gem.com"),
    "breezy": ("breezy.hr",),
    "jazzhr": ("jazzhr.com", "applytojob.com"),
    "notion": ("notion.site", "notion.so"),
}
_UNSUPPORTED_VENDOR_MARKERS: dict[str, tuple[str, ...]] = {
    "workable": ("apply.workable.com", "workable.com/spi"),
    "personio": ("personio.de", "personio.com"),
    "workday": ("myworkdayjobs.com", "workday.com"),
    "bamboohr": ("bamboohr.com",),
    "recruitee": ("recruitee.com",),
    "smartrecruiters": ("smartrecruiters.com",),
    "teamtailor": ("teamtailor.com",),
    "rippling": ("rippling.com/jobs", "ats.rippling.com"),
    "gem": ("jobs.gem.com", "gem.com/jobs"),
    "breezy": ("breezy.hr",),
    "jazzhr": ("jazzhr.com", "applytojob.com"),
    "notion": ("notion.site/", "notion.so/"),
}
_SUPPORTED_MARKERS = {
    "greenhouse": ("boards.greenhouse.io", "job-boards.greenhouse.io", "grnh.io", "window.greenhouse"),
    "lever": ("jobs.lever.co", "lever-job", "window.lever"),
    "ashby": ("jobs.ashbyhq.com", "window.ashby", "ashbyhq.com"),
}
UNSUPPORTED_ATS_VENDORS = tuple(_UNSUPPORTED_VENDOR_HOSTS)
_URL_RE = re.compile(r"https?://[^\s\"'<>()\\]+", re.IGNORECASE)
_ATS_TOKEN_RE = re.compile(r"(?:boards|job-boards)\.greenhouse\.io|grnh\.io|(?:jobs\.)?lever\.co|ashbyhq\.com", re.IGNORECASE)


def _host_matches(host: str, suffixes: tuple[str, ...]) -> bool:
    return any(host == suffix or host.endswith(f".{suffix}") for suffix in suffixes)


def provider_from_url(url: str | None) -> str | None:
    if not url:
        return None

    parsed = urlparse(url)
    host = parsed.netloc.casefold().split("@")[-1].split(":")[0]
    if host.startswith("www."):
        host = host[4:]

    if _host_matches(host, ("greenhouse.io", "grnh.io")):
        return "greenhouse"
    if _host_matches(host, ("lever.co",)):
        return "lever"
    if _host_matches(host, ("ashbyhq.com",)):
        return "ashby"
    return None


# Backwards-compatible alias used by existing enrichment code.
_provider_from_url = provider_from_url


def is_known_ats_host(url: str | None) -> bool:
    """Return True when a URL host belongs to a known ATS or careers platform."""
    if not url:
        return False
    host = urlparse(url).netloc.casefold().split("@")[-1].split(":")[0]
    if provider_from_url(url):
        return True
    return any(
        _host_matches(host, suffixes) for suffixes in _UNSUPPORTED_VENDOR_HOSTS.values()
    )


def _valid_supported_url(url: str | None, provider: str) -> bool:
    if not url:
        return False
    parsed = urlparse(url)
    if parsed.scheme not in {"http", "https"}:
        return False
    return provider_from_url(url) == provider


def _add_supported_reference(
    references: list[ATSReference],
    seen: set[tuple[str, str]],
    *,
    provider: str,
    url: str | None,
    base_url: str | None,
    source: str,
    evidence: str,
) -> None:
    if not url:
        return
    resolved = urljoin(base_url or "", url.strip())
    if not _valid_supported_url(resolved, provider):
        return
    key = (provider, resolved)
    if key in seen:
        return
    seen.add(key)
    references.append(
        ATSReference(provider=provider, board_url=resolved, source=source, evidence=evidence[:200])
    )


def _supported_provider_for_text(value: str) -> str | None:
    lowered = value.casefold()
    for provider, markers in _SUPPORTED_MARKERS.items():
        if any(marker in lowered for marker in markers):
            return provider
    return None


def find_supported_ats_references(html: str, base_url: str | None = None) -> list[ATSReference]:
    """Find supported ATS board references in links, embeds, scripts and inline data."""
    soup = BeautifulSoup(html or "", "html.parser")
    references: list[ATSReference] = []
    seen: set[tuple[str, str]] = set()

    for tag_name, attr_name, source in (
        ("a", "href", "anchor"),
        ("iframe", "src", "iframe"),
        ("script", "src", "script"),
    ):
        for tag in soup.find_all(tag_name):
            attr = tag.get(attr_name)
            if isinstance(attr, str):
                resolved = urljoin(base_url or "", attr.strip())
                provider = provider_from_url(resolved)
                if provider:
                    _add_supported_reference(
                        references,
                        seen,
                        provider=provider,
                        url=resolved,
                        base_url=base_url,
                        source=source,
                        evidence=tag.get_text(" ", strip=True) or attr,
                    )

    # Inline JSON, data attributes and JavaScript configuration often contain
    # board URLs that are not represented by an element attribute.
    raw = (html or "").replace("\\/", "/")
    for match in _URL_RE.finditer(raw):
        candidate = match.group(0).rstrip(".,;:")
        provider = provider_from_url(candidate)
        if provider:
            _add_supported_reference(
                references,
                seen,
                provider=provider,
                url=candidate,
                base_url=base_url,
                source="inline",
                evidence=candidate,
            )

    # Protocol-relative URLs can occur in embeds.
    for match in re.finditer(r"//(?:boards|job-boards)\.greenhouse\.io[^\s\"'<>]+", raw, re.IGNORECASE):
        candidate = f"https:{match.group(0)}"
        _add_supported_reference(
            references,
            seen,
            provider=provider_from_url(candidate) or "greenhouse",
            url=candidate,
            base_url=base_url,
            source="inline",
            evidence=candidate,
        )

    return references


def extract_unsupported_ats_vendors(html: str) -> set[str]:
    """Return unsupported ATS/careers vendor hints found in HTML or embedded URLs."""
    scan_html = (html or "").replace("\\/", "/")
    raw = scan_html.casefold()
    vendors: set[str] = set()
    for match in _URL_RE.finditer(scan_html):
        host = urlparse(match.group(0)).netloc.casefold().split("@")[-1].split(":")[0]
        for vendor, suffixes in _UNSUPPORTED_VENDOR_HOSTS.items():
            if _host_matches(host, suffixes):
                vendors.add(vendor)
    for vendor, markers in _UNSUPPORTED_VENDOR_MARKERS.items():
        if any(marker in raw for marker in markers):
            vendors.add(vendor)
    return vendors


def has_job_posting_jsonld(html: str) -> bool:
    """Detect a schema.org JobPosting inside JSON-LD blocks, ignoring malformed data."""
    soup = BeautifulSoup(html or "", "html.parser")

    def _contains_job_posting(value) -> bool:
        if isinstance(value, dict):
            types = value.get("@type")

            def _is_job_posting_type(item) -> bool:
                return isinstance(item, str) and item.rsplit("/", 1)[-1].casefold() == "jobposting"

            if _is_job_posting_type(types):
                return True
            if isinstance(types, list) and any(_is_job_posting_type(item) for item in types):
                return True
            return any(_contains_job_posting(item) for item in value.values())
        if isinstance(value, list):
            return any(_contains_job_posting(item) for item in value)
        return False

    for script in soup.find_all("script", attrs={"type": re.compile(r"application/ld\+json", re.I)}):
        text = script.string or script.get_text() or ""
        if not text.strip():
            continue
        try:
            parsed = json.loads(text)
        except (TypeError, ValueError):
            continue
        if _contains_job_posting(parsed):
            return True
    return False


def inspect_html_for_ats(html: str, base_url: str | None = None) -> PageATSAnalysis:
    references = find_supported_ats_references(html or "", base_url)
    signatures = extract_ats_signatures_from_html(html or "")
    return PageATSAnalysis(
        supported=references,
        signatures=signatures,
        unsupported_vendors=extract_unsupported_ats_vendors(html or ""),
        has_job_posting_jsonld=has_job_posting_jsonld(html or ""),
    )


def _is_timeout_error(exc: BaseException) -> bool:
    if isinstance(exc, (requests.Timeout, TimeoutError, SocketTimeout)):
        return True

    current: BaseException | None = exc
    seen: set[int] = set()
    while current is not None and id(current) not in seen:
        seen.add(id(current))
        if isinstance(current, (requests.Timeout, TimeoutError, SocketTimeout)):
            return True
        current = getattr(current, "__cause__", None) or getattr(current, "__context__", None)

    return "timed out" in str(exc).casefold()


def _is_dns_resolution_error(exc: BaseException) -> bool:
    current: BaseException | None = exc
    seen: set[int] = set()
    while current is not None and id(current) not in seen:
        seen.add(id(current))
        if isinstance(current, NameResolutionError):
            return True
        current = getattr(current, "__cause__", None) or getattr(current, "__context__", None)

    message = str(exc).casefold()
    return "failed to resolve" in message or "name or service not known" in message


def _is_host_unreachable_error(exc: BaseException) -> bool:
    current: BaseException | None = exc
    seen: set[int] = set()
    while current is not None and id(current) not in seen:
        seen.add(id(current))
        if isinstance(current, (requests.ConnectionError, requests.exceptions.SSLError)):
            return True
        current = getattr(current, "__cause__", None) or getattr(current, "__context__", None)

    message = str(exc).casefold()
    return "tlsv1 alert" in message or "ssl" in message


def _is_root_url(url: str) -> bool:
    path = urlparse(url).path or "/"
    return path == "/"


def extract_ats_signatures_from_html(html: str) -> set[str]:
    lowered = html.casefold()
    providers: set[str] = set()

    greenhouse_markers = ("boards.greenhouse.io", "grnh.io", "job-boards.greenhouse.io")
    lever_markers = ("jobs.lever.co", ".lever-job", "lever-job")
    ashby_markers = ("jobs.ashbyhq.com", "window.ashby", "ashbyhq.com")

    if any(marker in lowered for marker in greenhouse_markers):
        providers.add("greenhouse")
    if any(marker in lowered for marker in lever_markers):
        providers.add("lever")
    if any(marker in lowered for marker in ashby_markers):
        providers.add("ashby")

    return providers


def fetch_url(session: requests.Session, url: str, config: CrawlerConfig) -> requests.Response | None:
    last_error: Exception | None = None
    last_status_code: int | None = None
    for attempt in range(1, max(config.max_retries, 1) + 1):
        try:
            response = safe_get(session, url, config)
        except requests.RequestException as exc:
            last_error = exc
            logger.debug("request attempt %d failed for %s: %s", attempt, url, exc)

            if isinstance(exc, SSRFBlockedError):
                raise ATSRequestFailure("blocked_url", url, str(exc)) from exc

            # DNS and timeout failures are terminal for enrichment_ats_enrichment; do not retry.
            if _is_dns_resolution_error(exc):
                raise ATSRequestFailure("dns_resolution", url, str(exc)) from exc
            if _is_timeout_error(exc):
                raise ATSRequestFailure("timeout", url, str(exc)) from exc

            if attempt < max(config.max_retries, 1):
                time.sleep(_delay_seconds(config, attempt))
            continue

        if response.status_code in _TRANSIENT_STATUS_CODES and attempt < max(config.max_retries, 1):
            last_status_code = response.status_code
            logger.debug("transient status %d for %s on attempt %d", response.status_code, url, attempt)
            time.sleep(_delay_seconds(config, attempt))
            continue

        if response.status_code >= 400:
            last_status_code = response.status_code
            logger.debug("request returned non-success status %d for %s", response.status_code, url)
            if response.status_code in _HOST_UNAVAILABLE_STATUS_CODES:
                raise ATSRequestFailure("host_unavailable", url, f"status {response.status_code}")
            return None
        return response

    if last_error:
        logger.debug("request exhausted retries for %s: %s", url, last_error)
        if _is_host_unreachable_error(last_error):
            raise ATSRequestFailure("host_unreachable", url, str(last_error)) from last_error
    return None


def detect_ats_provider(candidate_urls: list[str], config: CrawlerConfig, session: requests.Session | None = None) -> ATSDetectionResult | None:
    if not candidate_urls:
        return None

    owned_session = session is None
    if session is None:
        session = requests.Session()
        session.headers.update({"User-Agent": config.user_agent})

    detected_links: list[tuple[str, str]] = []
    detected_signatures: set[str] = set()
    skipped_hosts: set[str] = set()

    try:
        for candidate_url in candidate_urls:
            host = urlparse(candidate_url).netloc.casefold()
            if host in skipped_hosts:
                logger.debug("skipping ATS detection for %s after host-level failure on %s", candidate_url, host)
                continue

            direct_provider = _provider_from_url(candidate_url)
            if direct_provider:
                return ATSDetectionResult(provider=direct_provider, board_url=candidate_url, checked_url=candidate_url)

            try:
                response = fetch_url(session, candidate_url, config)
            except ATSRequestFailure as exc:
                if exc.failure_type == "blocked_url":
                    skipped_hosts.add(host)
                    logger.debug("skipping blocked ATS candidate host %s: %s", host, exc)
                    continue
                if exc.failure_type in {"dns_resolution", "timeout", "host_unreachable"}:
                    skipped_hosts.add(host)
                    logger.debug("skipping remaining ATS candidates for host %s after %s failure", host, exc.failure_type)
                    continue
                if exc.failure_type == "host_unavailable" and _is_root_url(candidate_url):
                    skipped_hosts.add(host)
                    logger.debug("skipping remaining ATS candidates for host %s after root returned unavailable status", host)
                    continue
                raise

            if response is None:
                continue

            response_provider = _provider_from_url(response.url)
            if response_provider:
                return ATSDetectionResult(provider=response_provider, board_url=response.url, checked_url=candidate_url)

            for reference in find_supported_ats_references(response.text, response.url):
                if reference.provider and reference.board_url:
                    detected_links.append((reference.provider, reference.board_url))

            detected_signatures.update(extract_ats_signatures_from_html(response.text))

        if detected_links:
            detected_links.sort(key=lambda item: _PROVIDER_PRECEDENCE.get(item[0], len(_PROVIDER_PRECEDENCE)))
            provider, board_url = detected_links[0]
            if len({item[0] for item in detected_links}) > 1:
                logger.debug("ambiguous ATS links detected for %s: %s", candidate_urls[0], sorted({item[0] for item in detected_links}))
            return ATSDetectionResult(provider=provider, board_url=board_url, checked_url=candidate_urls[0])

        if detected_signatures:
            provider = sorted(detected_signatures, key=lambda item: _PROVIDER_PRECEDENCE.get(item, len(_PROVIDER_PRECEDENCE)))[0]
            if len(detected_signatures) > 1:
                logger.debug("ambiguous ATS signatures detected for %s: %s", candidate_urls[0], sorted(detected_signatures))
            return ATSDetectionResult(provider=provider, checked_url=candidate_urls[0])

        return None
    finally:
        if owned_session:
            session.close()