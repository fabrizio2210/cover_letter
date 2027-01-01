from __future__ import annotations

import posixpath
import re
from dataclasses import dataclass, field
from urllib.parse import parse_qsl, urlencode, urljoin, urlsplit, urlunsplit

from bs4 import BeautifulSoup, Tag

from src.python.web_crawler.sources.ats_detector import is_known_ats_host

_STATIC_EXTENSIONS = (
    ".pdf",
    ".png",
    ".jpg",
    ".jpeg",
    ".webp",
    ".svg",
    ".ico",
    ".zip",
    ".css",
    ".js",
    ".xml",
    ".mp4",
)
_NOISE_SEGMENTS = {
    "privacy",
    "terms",
    "legal",
    "cookie",
    "cookies",
    "login",
    "signin",
    "signup",
    "register",
    "pricing",
    "blog",
    "press",
    "news",
    "docs",
    "status",
}
_SOCIAL_HOSTS = {
    "twitter.com",
    "x.com",
    "facebook.com",
    "instagram.com",
    "linkedin.com",
    "youtube.com",
    "github.com",
    "tiktok.com",
    "pinterest.com",
}
_STRONG_HIRING_RE = re.compile(
    r"\b(careers?|jobs?|join us|join the team|work with us|open positions?|open roles?|"
    r"hiring|we(?:'re| are) hiring|life at|come build)\b",
    re.IGNORECASE,
)
_CAREERS_PAGE_RE = re.compile(
    r"\b(careers?|jobs?|join us|join the team|work with us|open positions?|open roles?|hiring|life at)\b",
    re.IGNORECASE,
)
_REGION_ORDER = ("header", "nav", "footer", "main")


@dataclass(slots=True)
class LinkCandidate:
    url: str
    anchor_text: str
    label: str
    dom_region: str
    insertion_order: int = 0
    raw_score: float = 0.0
    incoming_score: float = 0.0

    @property
    def candidate_text(self) -> str:
        path = urlsplit(self.url)
        host_and_path = f"{path.netloc}{path.path}"
        return f"{self.anchor_text} | {self.label} | {host_and_path} | {self.dom_region}"

    @property
    def effective_score(self) -> float:
        return self.raw_score


@dataclass(slots=True)
class PageSignals:
    title: str = ""
    h1: str = ""
    visible_text_length: int = 0
    valid_link_count: int = 0


def normalize_domain(domain: str | None) -> str:
    if not domain:
        return ""
    value = domain.strip().casefold()
    if "://" in value:
        value = urlsplit(value).netloc
    value = value.split("/")[0].split("@")[-1].split(":")[0]
    if value.startswith("www."):
        value = value[4:]
    return value.strip(".")


def canonicalize_url(url: str, base_url: str | None = None) -> str | None:
    resolved = urljoin(base_url or "", (url or "").strip())
    try:
        parts = urlsplit(resolved)
    except ValueError:
        return None
    scheme = parts.scheme.casefold()
    if scheme not in {"http", "https"} or not parts.hostname:
        return None
    host = parts.hostname.casefold()
    port = parts.port
    netloc = host
    if port and not ((scheme == "http" and port == 80) or (scheme == "https" and port == 443)):
        netloc = f"{host}:{port}"
    if parts.username or parts.password:
        return None
    path = parts.path or "/"
    trailing = path.endswith("/")
    path = posixpath.normpath(path)
    if not path.startswith("/"):
        path = f"/{path}"
    if path == ".":
        path = "/"
    if trailing and path != "/":
        path = f"{path}/"
    query = urlencode(sorted(parse_qsl(parts.query, keep_blank_values=True)))
    return urlunsplit((scheme, netloc, path, query, ""))


def _host_matches_domain(host: str, domain: str) -> bool:
    if not host or not domain:
        return False
    return host == domain or host.endswith(f".{domain}")


def _is_social(host: str) -> bool:
    return any(host == item or host.endswith(f".{item}") for item in _SOCIAL_HOSTS)


def _is_noise_path(path: str) -> bool:
    segments = [segment.casefold() for segment in path.split("/") if segment]
    return any(segment in _NOISE_SEGMENTS for segment in segments)


def _has_static_asset_extension(path: str) -> bool:
    lowered = path.casefold()
    return any(lowered.endswith(extension) for extension in _STATIC_EXTENSIONS)


def _visible_text_length(soup: BeautifulSoup) -> int:
    clone = BeautifulSoup(str(soup), "html.parser")
    for tag in clone(["script", "style", "noscript", "template"]):
        tag.decompose()
    return len(" ".join(clone.stripped_strings))


def _region_for_tag(tag: Tag) -> str:
    current: Tag | None = tag
    while current is not None:
        name = getattr(current, "name", "")
        if name in _REGION_ORDER:
            return name
        current = current.parent if isinstance(current.parent, Tag) else None
    return "main"


def _label_for_anchor(anchor: Tag) -> str:
    values: list[str] = []
    for attr in ("title", "aria-label"):
        value = anchor.get(attr)
        if isinstance(value, str) and value.strip():
            values.append(value.strip())
    for image in anchor.find_all("img", alt=True):
        alt = image.get("alt")
        if isinstance(alt, str) and alt.strip():
            values.append(alt.strip())
            break
    return " ".join(dict.fromkeys(values))


def _valid_anchors(html: str, base_url: str) -> list[tuple[str, str, str, str]]:
    soup = BeautifulSoup(html or "", "html.parser")
    results: list[tuple[str, str, str, str]] = []
    for anchor in soup.find_all("a", href=True):
        href = anchor.get("href")
        if not isinstance(href, str):
            continue
        canonical = canonicalize_url(href, base_url)
        if not canonical:
            continue
        anchor_text = " ".join(anchor.stripped_strings)
        results.append((canonical, anchor_text, _label_for_anchor(anchor), _region_for_tag(anchor)))
    return results


def extract_page_signals(html: str, base_url: str) -> PageSignals:
    soup = BeautifulSoup(html or "", "html.parser")
    title_tag = soup.find("title")
    h1_tag = soup.find("h1")
    title = " ".join(title_tag.stripped_strings) if isinstance(title_tag, Tag) else ""
    h1 = " ".join(h1_tag.stripped_strings) if isinstance(h1_tag, Tag) else ""
    anchors = [tag for tag in soup.find_all("a", href=True) if isinstance(tag.get("href"), str)]
    return PageSignals(
        title=title,
        h1=h1,
        visible_text_length=_visible_text_length(soup),
        valid_link_count=len([tag for tag in anchors if canonicalize_url(tag["href"], base_url)]),
    )


def is_probable_js_shell(signals: PageSignals) -> bool:
    return signals.visible_text_length < 200 and signals.valid_link_count < 3


def looks_like_careers_page(signals: PageSignals) -> bool:
    return bool(_CAREERS_PAGE_RE.search(f"{signals.title} {signals.h1}"))


def extract_link_candidates(
    html: str,
    base_url: str,
    company_domain: str,
    *,
    max_candidates: int = 50,
    allow_strong_external: bool = True,
) -> list[LinkCandidate]:
    domain = normalize_domain(company_domain) or normalize_domain(urlsplit(base_url).netloc)
    raw = _valid_anchors(html, base_url)
    filtered: list[LinkCandidate] = []
    seen: set[str] = set()
    order = 0
    for url, anchor_text, label, region in raw:
        parts = urlsplit(url)
        host = parts.hostname or ""
        if url in seen:
            continue
        if _has_static_asset_extension(parts.path):
            continue
        if _is_noise_path(parts.path):
            continue
        if _is_social(host) and not _host_matches_domain(host, domain):
            continue
        same_domain = _host_matches_domain(host, domain)
        if not same_domain:
            strong_intent = allow_strong_external and bool(
                _STRONG_HIRING_RE.search(f"{anchor_text} {label}")
            )
            if not is_known_ats_host(url) and not strong_intent:
                continue
        candidate = LinkCandidate(
            url=url,
            anchor_text=anchor_text[:300],
            label=label[:300],
            dom_region=region,
            insertion_order=order,
        )
        order += 1
        seen.add(url)
        filtered.append(candidate)

    # Keep structural navigation ahead of main content before applying the cap,
    # preserving the original order within each region.
    priority = {"header": 0, "nav": 1, "footer": 2, "main": 3}
    filtered.sort(key=lambda item: (priority.get(item.dom_region, 4), item.insertion_order))
    return filtered[: max(0, max_candidates)]
