from __future__ import annotations

import ipaddress
import logging
import socket
import threading
from dataclasses import dataclass
from urllib.parse import urljoin, urlsplit

import requests
import urllib3
from requests.adapters import HTTPAdapter
from urllib3.connection import HTTPConnection, HTTPSConnection
from urllib3.connectionpool import HTTPConnectionPool, HTTPSConnectionPool
from urllib3.poolmanager import PoolManager

from src.python.web_crawler.config import CrawlerConfig

logger = logging.getLogger(__name__)

MAX_URL_LENGTH = 2048
_REDIRECT_STATUS_CODES = {301, 302, 303, 307, 308}
_BLOCKED_HOST_SUFFIXES = (
    ".localhost",
    ".local",
    ".localdomain",
    ".internal",
    ".home.arpa",
    ".lan",
    ".intranet",
    ".corp",
    ".private",
    ".test",
    ".invalid",
    ".example",
)
_BLOCKED_NETWORKS = tuple(
    ipaddress.ip_network(cidr)
    for cidr in (
        "0.0.0.0/8",
        "100.64.0.0/10",
        "192.0.0.0/24",
        "192.0.2.0/24",
        "198.18.0.0/15",
        "198.51.100.0/24",
        "203.0.113.0/24",
        "240.0.0.0/4",
        "255.255.255.255/32",
        "2001:db8::/32",
        "64:ff9b::/96",
    )
)

_RequestsSession = requests.Session
_pinned_ips = threading.local()


class SafeHTTPError(requests.RequestException):
    """Base class for errors raised by the safe HTTP helpers."""


class SSRFBlockedError(SafeHTTPError):
    """Raised when a URL targets a disallowed scheme, credential, or host."""


class URLResolutionError(SafeHTTPError):
    """Raised when a hostname cannot be resolved for validation."""


class TooManyRedirectsError(SafeHTTPError):
    """Raised when a request exceeds the redirect hop limit."""


def _pinned_ips_for_thread() -> dict[tuple[str, int], str]:
    mapping = getattr(_pinned_ips, "mapping", None)
    if mapping is None:
        mapping = {}
        _pinned_ips.mapping = mapping
    return mapping


def _set_pinned_ip(host: str, port: int, ip: str) -> None:
    _pinned_ips_for_thread()[(host.casefold(), port)] = ip


def _get_pinned_ip(host: str, port: int) -> str | None:
    return _pinned_ips_for_thread().get((host.casefold(), port))


def _clear_pinned_ips() -> None:
    _pinned_ips.mapping = {}


@dataclass(slots=True)
class _ValidatedURL:
    url: str
    host: str
    port: int
    pinned_ip: str | None


def _is_public_ip(raw_ip: str) -> bool:
    try:
        ip = ipaddress.ip_address(raw_ip)
    except ValueError:
        return False
    if isinstance(ip, ipaddress.IPv6Address) and ip.ipv4_mapped is not None:
        ip = ip.ipv4_mapped
    if (
        not ip.is_global
        or ip.is_private
        or ip.is_loopback
        or ip.is_link_local
        or ip.is_multicast
        or ip.is_reserved
        or ip.is_unspecified
    ):
        return False
    return not any(ip in network for network in _BLOCKED_NETWORKS if ip.version == network.version)


def _resolve_host_addresses(host: str, port: int) -> list[str]:
    try:
        infos = socket.getaddrinfo(host, port, type=socket.SOCK_STREAM)
    except socket.gaierror as exc:
        raise URLResolutionError(f"Failed to resolve host {host}: {exc}") from exc
    addresses: list[str] = []
    for info in infos:
        sockaddr = info[4]
        if not sockaddr:
            continue
        address = str(sockaddr[0])
        if address not in addresses:
            addresses.append(address)
    return addresses


def _validate_url(url: str, *, resolve_dns: bool = True) -> _ValidatedURL:
    if not url or len(url) > MAX_URL_LENGTH:
        raise SSRFBlockedError("URL is empty or exceeds maximum length")
    if any(ch in url for ch in "\r\n\t "):
        raise SSRFBlockedError("URL contains whitespace or control characters")

    parsed = urlsplit(url)
    scheme = parsed.scheme.casefold()
    if scheme not in {"http", "https"}:
        raise SSRFBlockedError(f"Unsupported URL scheme: {parsed.scheme!r}")
    if parsed.username is not None or parsed.password is not None:
        raise SSRFBlockedError("URL credentials are not allowed")
    if not parsed.hostname:
        raise SSRFBlockedError("URL is missing a host")
    if "%" in parsed.hostname:
        raise SSRFBlockedError("URL host zones are not allowed")

    try:
        port = parsed.port or (443 if scheme == "https" else 80)
    except ValueError as exc:
        raise SSRFBlockedError("URL has an invalid port") from exc

    host = parsed.hostname.rstrip(".").casefold()
    if not host:
        raise SSRFBlockedError("URL is missing a host")

    # Literal IPv4/IPv6 address.
    try:
        ip = ipaddress.ip_address(host)
    except ValueError:
        ip = None
    if ip is not None:
        if not _is_public_ip(str(ip)):
            raise SSRFBlockedError("URL targets a non-public IP address")
        return _ValidatedURL(url=url, host=host, port=port, pinned_ip=None)

    if host == "localhost" or any(host.endswith(suffix) for suffix in _BLOCKED_HOST_SUFFIXES):
        raise SSRFBlockedError("URL targets a local/internal hostname")
    if "." not in host:
        raise SSRFBlockedError("URL targets a single-label internal hostname")

    if not resolve_dns:
        return _ValidatedURL(url=url, host=host, port=port, pinned_ip=None)

    addresses = _resolve_host_addresses(host, port)
    if not addresses:
        raise URLResolutionError(f"Failed to resolve host {host}: no addresses returned")
    for address in addresses:
        if not _is_public_ip(address):
            raise SSRFBlockedError("URL host resolves to a non-public IP address")
    return _ValidatedURL(url=url, host=host, port=port, pinned_ip=addresses[0])


def validate_url(url: str, *, resolve_dns: bool = True) -> str | None:
    """Validate a URL for safe outbound fetching.

    Returns the pinned IP address when the host was resolved, otherwise None.
    Raises SSRFBlockedError or URLResolutionError.
    """
    return _validate_url(url, resolve_dns=resolve_dns).pinned_ip


class _PinnedHTTPConnection(HTTPConnection):
    def _new_conn(self):
        pinned = _get_pinned_ip(self.host, self.port) if self.proxy is None else None
        if not pinned:
            return super()._new_conn()
        original_dns_host = self._dns_host
        try:
            self._dns_host = pinned
            return super()._new_conn()
        finally:
            self._dns_host = original_dns_host


class _PinnedHTTPSConnection(HTTPSConnection):
    def _new_conn(self):
        pinned = _get_pinned_ip(self.host, self.port) if self.proxy is None else None
        if not pinned:
            return super()._new_conn()
        original_dns_host = self._dns_host
        try:
            self._dns_host = pinned
            return super()._new_conn()
        finally:
            self._dns_host = original_dns_host


class _PinnedHTTPConnectionPool(HTTPConnectionPool):
    ConnectionCls = _PinnedHTTPConnection


class _PinnedHTTPSConnectionPool(HTTPSConnectionPool):
    ConnectionCls = _PinnedHTTPSConnection


class _PinnedHTTPAdapter(HTTPAdapter):
    def init_poolmanager(self, connections, maxsize, block=False, **pool_kwargs):
        self.poolmanager = PoolManager(num_pools=connections, maxsize=maxsize, block=block, **pool_kwargs)
        self.poolmanager.pool_classes_by_scheme = {
            "http": _PinnedHTTPConnectionPool,
            "https": _PinnedHTTPSConnectionPool,
        }


def _ensure_pinned_adapter(session: requests.Session) -> None:
    if not isinstance(session, _RequestsSession):
        return
    adapters = getattr(session, "adapters", None)
    if not isinstance(adapters, dict):
        return
    has_pinned = any(isinstance(adapter, _PinnedHTTPAdapter) for adapter in adapters.values())
    if has_pinned:
        return
    session.mount("http://", _PinnedHTTPAdapter())
    session.mount("https://", _PinnedHTTPAdapter())


def _timeout_for(config: CrawlerConfig) -> tuple[float, float]:
    connect_timeout = max(float(getattr(config, "http_connect_timeout_seconds", 5)), 0.1)
    read_timeout = max(float(config.http_timeout_seconds), 0.1)
    return (min(connect_timeout, read_timeout), read_timeout)


def _max_response_bytes(config: CrawlerConfig) -> int:
    value = int(getattr(config, "http_max_response_bytes", 5 * 1024 * 1024))
    return max(value, 1)


def _max_redirects(config: CrawlerConfig) -> int:
    return max(int(getattr(config, "http_max_redirects", 5)), 0)


_RequestsResponse = requests.Response


def _cap_response_body(response, max_bytes: int) -> None:
    if not isinstance(response, _RequestsResponse):
        return
    if response.status_code in (204, 304):
        return
    chunks: list[bytes] = []
    total = 0
    truncated = False
    try:
        for chunk in response.iter_content(chunk_size=65536):
            if not chunk:
                continue
            remaining = max_bytes - total
            if remaining <= 0:
                truncated = True
                break
            if len(chunk) > remaining:
                chunks.append(chunk[:remaining])
                total += remaining
                truncated = True
                break
            chunks.append(chunk)
            total += len(chunk)
    finally:
        response._content = b"".join(chunks)
        response._content_consumed = True
        response.close()
    if truncated:
        logger.warning("safe_http: response body for %s exceeded %d bytes and was truncated", response.url, max_bytes)


def _response_headers(response) -> dict:
    headers = getattr(response, "headers", None)
    return headers if isinstance(headers, dict) or hasattr(headers, "get") else {}


def _redirect_location(response) -> str | None:
    if response.status_code not in _REDIRECT_STATUS_CODES:
        return None
    headers = _response_headers(response)
    location = headers.get("Location") or headers.get("location")
    return str(location).strip() if location else None


_SENSITIVE_HEADERS = {"authorization", "proxy-authorization", "cookie", "x-api-key"}


def _strip_sensitive_headers_for_redirect(kwargs: dict, previous_url: str, next_url: str) -> None:
    headers = kwargs.get("headers")
    if not isinstance(headers, dict):
        return
    previous = urlsplit(previous_url)
    next_parts = urlsplit(next_url)
    if (previous.scheme, previous.netloc) == (next_parts.scheme, next_parts.netloc):
        return
    filtered = {key: value for key, value in headers.items() if key.casefold() not in _SENSITIVE_HEADERS}
    if filtered:
        kwargs["headers"] = filtered
    else:
        kwargs.pop("headers", None)


def _send(
    session: requests.Session,
    dispatch: str,
    method: str,
    url: str,
    *,
    timeout: tuple[float, float],
    **kwargs,
):
    params = {
        "timeout": timeout,
        "allow_redirects": False,
        "stream": True,
    }
    params.update(kwargs)
    if dispatch == "request":
        return session.request(method, url, **params)
    return getattr(session, dispatch)(url, **params)


def _safe_request(
    session: requests.Session,
    dispatch: str,
    method: str,
    url: str,
    config: CrawlerConfig,
    **kwargs,
):
    _ensure_pinned_adapter(session)
    method = method.upper()
    timeout = _timeout_for(config)
    max_redirects = _max_redirects(config)
    max_bytes = _max_response_bytes(config)
    request_kwargs = dict(kwargs)
    request_kwargs.pop("timeout", None)
    request_kwargs.pop("allow_redirects", None)
    request_kwargs.pop("stream", None)
    current_url = url
    current_method = method
    current_dispatch = dispatch
    current_kwargs = dict(request_kwargs)

    try:
        for hop in range(max_redirects + 1):
            validated = _validate_url(current_url, resolve_dns=True)
            if validated.pinned_ip:
                _set_pinned_ip(validated.host, validated.port, validated.pinned_ip)

            response = _send(
                session,
                current_dispatch,
                current_method,
                current_url,
                timeout=timeout,
                **current_kwargs,
            )

            location = _redirect_location(response)
            if location is None:
                _cap_response_body(response, max_bytes)
                return response

            if hop >= max_redirects:
                try:
                    response.close()
                except Exception:
                    pass
                raise TooManyRedirectsError(f"Exceeded {max_redirects} redirects for {url}")

            next_url = urljoin(current_url, location)
            try:
                response.close()
            except Exception:
                pass
            if response.status_code == 303 or (
                response.status_code in (301, 302) and current_method == "POST"
            ):
                current_method = "GET"
                current_dispatch = "get" if dispatch != "request" else "request"
                current_kwargs.pop("json", None)
                current_kwargs.pop("data", None)
            _strip_sensitive_headers_for_redirect(current_kwargs, current_url, next_url)
            current_kwargs.pop("params", None)
            current_url = next_url

        raise TooManyRedirectsError(f"Exceeded {max_redirects} redirects for {url}")
    finally:
        _clear_pinned_ips()


def safe_get(session: requests.Session, url: str, config: CrawlerConfig, **kwargs):
    return _safe_request(session, "get", "GET", url, config, **kwargs)


def safe_head(session: requests.Session, url: str, config: CrawlerConfig, **kwargs):
    return _safe_request(session, "head", "HEAD", url, config, **kwargs)


def safe_post(session: requests.Session, url: str, config: CrawlerConfig, **kwargs):
    return _safe_request(session, "post", "POST", url, config, **kwargs)


def safe_request(session: requests.Session, method: str, url: str, config: CrawlerConfig, **kwargs):
    return _safe_request(session, "request", method.upper(), url, config, **kwargs)
