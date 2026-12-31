from __future__ import annotations

import unittest
from unittest.mock import Mock, patch

import requests

from src.python.web_crawler.config import CrawlerConfig
from src.python.web_crawler.safe_http import (
    MAX_URL_LENGTH,
    SSRFBlockedError,
    TooManyRedirectsError,
    URLResolutionError,
    _PinnedHTTPAdapter,
    safe_get,
    safe_head,
    safe_post,
    validate_url,
)


def _make_config(**kwargs) -> CrawlerConfig:
    defaults = dict(
        mongo_host="mongodb://localhost:27017/",
        db_name="test",
        http_connect_timeout_seconds=3,
        http_timeout_seconds=10,
        http_max_redirects=5,
        http_max_response_bytes=10 * 1024 * 1024,
    )
    defaults.update(kwargs)
    return CrawlerConfig(**defaults)


class FakeResponse:
    def __init__(self, status_code=200, headers=None, url="https://example.com/start", body=b""):
        self.status_code = status_code
        self.headers = headers or {}
        self.url = url
        self._body = body
        self.closed = False

    def close(self):
        self.closed = True


class StreamingResponse(requests.Response):
    def __init__(self, chunks, status_code=200, url="https://example.com/"):
        super().__init__()
        self.status_code = status_code
        self.url = url
        self._chunks = list(chunks)

    def iter_content(self, chunk_size=1, decode_unicode=False):
        for chunk in self._chunks:
            yield chunk


class SafeHTTPValidationTests(unittest.TestCase):
    def test_accepts_public_http_and_https_urls(self):
        with patch(
            "src.python.web_crawler.safe_http._resolve_host_addresses",
            return_value=["93.184.216.34"],
        ):
            self.assertEqual(validate_url("https://example.com/jobs/1"), "93.184.216.34")
            self.assertEqual(validate_url("http://example.com/"), "93.184.216.34")

    def test_accepts_public_ip_literals_without_dns(self):
        self.assertIsNone(validate_url("https://8.8.8.8/job"))
        self.assertIsNone(validate_url("https://[2606:4700:4700::1111]/job"))

    def test_rejects_disallowed_schemes_and_credentials(self):
        for url in (
            "ftp://example.com/file",
            "file:///etc/passwd",
            "javascript:alert(1)",
            "https://user:pass@example.com/job",
            "https://user@example.com/job",
            "not a url",
        ):
            with self.subTest(url=url):
                with self.assertRaises(SSRFBlockedError):
                    validate_url(url)

    def test_rejects_internal_hostnames_and_private_ip_literals(self):
        for url in (
            "https://localhost/job",
            "https://api.localhost/job",
            "https://coverletter_backend:9090/metrics",
            "https://service.internal/job",
            "https://printer.local/job",
            "https://acme.test/job",
            "https://127.0.0.1:9090/metrics",
            "https://10.0.0.5/job",
            "https://172.16.4.1/job",
            "https://192.168.1.10/job",
            "https://169.254.169.254/latest/meta-data",
            "https://100.64.0.1/job",
            "https://224.0.0.1/job",
            "https://0.0.0.0/job",
            "https://[::1]/job",
            "https://[fc00::1]/job",
            "https://[fe80::1]/job",
            "https://[::ffff:127.0.0.1]/job",
        ):
            with self.subTest(url=url):
                with self.assertRaises(SSRFBlockedError):
                    validate_url(url)

    def test_rejects_too_long_urls(self):
        with self.assertRaises(SSRFBlockedError):
            validate_url("https://example.com/" + "a" * MAX_URL_LENGTH)

    def test_rejects_hostnames_resolving_to_private_addresses(self):
        for addresses in (["10.0.0.5"], ["93.184.216.34", "127.0.0.1"], ["::1"]):
            with self.subTest(addresses=addresses):
                with patch(
                    "src.python.web_crawler.safe_http._resolve_host_addresses",
                    return_value=addresses,
                ):
                    with self.assertRaises(SSRFBlockedError):
                        validate_url("https://example.com/job")

    def test_dns_resolution_failure_raises_resolution_error(self):
        with patch(
            "src.python.web_crawler.safe_http._resolve_host_addresses",
            side_effect=URLResolutionError("Failed to resolve host example.com"),
        ):
            with self.assertRaises(URLResolutionError):
                validate_url("https://example.com/job")


class SafeHTTPRequestTests(unittest.TestCase):
    def setUp(self):
        self.config = _make_config()
        resolver_patch = patch(
            "src.python.web_crawler.safe_http._resolve_host_addresses",
            return_value=["93.184.216.34"],
        )
        resolver_patch.start()
        self.addCleanup(resolver_patch.stop)

    def test_get_disables_automatic_redirects_and_sets_timeouts(self):
        session = Mock()
        response = FakeResponse(200, url="https://example.com/start")
        session.get.return_value = response

        result = safe_get(session, "https://example.com/start", self.config)

        self.assertIs(result, response)
        kwargs = session.get.call_args.kwargs
        self.assertFalse(kwargs["allow_redirects"])
        self.assertTrue(kwargs["stream"])
        self.assertEqual(kwargs["timeout"], (3.0, 10.0))

    def test_head_and_post_dispatch_to_session_methods(self):
        session = Mock()
        session.head.return_value = FakeResponse(200)
        session.post.return_value = FakeResponse(200)

        safe_head(session, "https://example.com/", self.config)
        safe_post(session, "https://example.com/", self.config, json={"q": "x"})

        session.head.assert_called_once()
        session.post.assert_called_once()
        self.assertEqual(session.post.call_args.kwargs["json"], {"q": "x"})

    def test_follows_valid_redirect_after_revalidation(self):
        session = Mock()
        first = FakeResponse(302, {"Location": "/next"}, url="https://example.com/start")
        second = FakeResponse(200, url="https://example.com/next")
        session.get.side_effect = [first, second]
        with patch(
            "src.python.web_crawler.safe_http._resolve_host_addresses",
            return_value=["93.184.216.34"],
        ):
            result = safe_get(session, "https://example.com/start", self.config)

        self.assertIs(result, second)
        self.assertTrue(first.closed)
        self.assertEqual(session.get.call_count, 2)
        self.assertEqual(session.get.call_args_list[1].args[0], "https://example.com/next")

    def test_redirect_to_private_host_is_blocked(self):
        session = Mock()
        session.get.return_value = FakeResponse(
            302,
            {"Location": "http://127.0.0.1:9090/metrics"},
            url="https://example.com/start",
        )

        with self.assertRaises(SSRFBlockedError):
            safe_get(session, "https://example.com/start", self.config)

        self.assertEqual(session.get.call_count, 1)

    def test_cross_host_redirect_strips_sensitive_headers(self):
        session = Mock()
        session.get.side_effect = [
            FakeResponse(302, {"Location": "https://other.example.com/next"}),
            FakeResponse(200, url="https://other.example.com/next"),
        ]
        with patch(
            "src.python.web_crawler.safe_http._resolve_host_addresses",
            return_value=["93.184.216.34"],
        ):
            safe_get(
                session,
                "https://example.com/start",
                self.config,
                headers={"X-API-KEY": "secret", "Accept": "application/json"},
            )

        first_headers = session.get.call_args_list[0].kwargs["headers"]
        second_headers = session.get.call_args_list[1].kwargs["headers"]
        self.assertEqual(first_headers["X-API-KEY"], "secret")
        self.assertNotIn("X-API-KEY", second_headers)
        self.assertEqual(second_headers["Accept"], "application/json")

    def test_redirect_hop_limit(self):
        config = _make_config(http_max_redirects=2)
        session = Mock()
        session.get.side_effect = [
            FakeResponse(302, {"Location": "https://example.com/2"}),
            FakeResponse(302, {"Location": "https://example.com/3"}),
            FakeResponse(302, {"Location": "https://example.com/4"}),
        ]

        with self.assertRaises(TooManyRedirectsError):
            safe_get(session, "https://example.com/1", config)
        self.assertEqual(session.get.call_count, 3)

    def test_post_redirect_302_converts_to_get_and_drops_body(self):
        session = Mock()
        session.post.return_value = FakeResponse(302, {"Location": "https://example.com/next"})
        session.get.return_value = FakeResponse(200, url="https://example.com/next")

        result = safe_post(
            session,
            "https://example.com/start",
            self.config,
            json={"a": 1},
        )

        self.assertEqual(result.status_code, 200)
        self.assertEqual(session.post.call_count, 1)
        self.assertEqual(session.get.call_count, 1)
        self.assertNotIn("json", session.get.call_args.kwargs)

    def test_response_body_is_capped_and_truncated(self):
        config = _make_config(http_max_response_bytes=5)
        session = Mock()
        response = StreamingResponse([b"abc", b"defgh"], url="https://example.com/")
        session.get.return_value = response

        result = safe_get(session, "https://example.com/", config)

        self.assertEqual(result.content, b"abcde")
        self.assertTrue(result._content_consumed)

    def test_mounts_pinned_adapter_on_real_session(self):
        session = requests.Session()
        self.addCleanup(session.close)
        session.mount("http://", Mock())
        session.mount("https://", Mock())
        session.get = Mock(return_value=FakeResponse(200))

        safe_get(session, "https://example.com/", self.config)

        self.assertIsInstance(session.adapters["http://"], _PinnedHTTPAdapter)
        self.assertIsInstance(session.adapters["https://"], _PinnedHTTPAdapter)


if __name__ == "__main__":
    unittest.main()
