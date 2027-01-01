from __future__ import annotations

import unittest
from unittest.mock import patch

from src.python.web_crawler.config import CrawlerConfig
from src.python.web_crawler.serper_guard import SerperCallDenied
from src.python.web_crawler.sources.ats_slug_resolver import extract_slug_from_url, resolve_slug, resolve_slug_via_search_dorking


class FakeSerperGuard:
    def __init__(self, deny=False):
        self.deny = deny
        self.reserved = 0
        self.successes = 0
        self.failures = 0

    def reserve_call(self):
        self.reserved += 1
        if self.deny:
            raise SerperCallDenied("budget_exhausted", 60)

    def record_success(self):
        self.successes += 1

    def record_failure(self):
        self.failures += 1


class FakeResponse:
    def __init__(self, url: str, payload: dict | None = None, status_code: int = 200):
        self.url = url
        self._payload = payload or {}
        self.status_code = status_code

    def json(self):
        return self._payload


class AtsSlugResolverTests(unittest.TestCase):
    def setUp(self):
        self.config = CrawlerConfig(
            mongo_host="mongodb://localhost:27017/",
            db_name="cover_letter",
            serper_api_key="test-key",
        )

    def test_extract_slug_from_url_supports_greenhouse_query_format(self):
        slug = extract_slug_from_url("https://boards.greenhouse.io/embed/job_board?for=acme", "greenhouse")
        self.assertEqual(slug, "acme")

    def test_extract_slug_from_url_supports_provider_paths(self):
        self.assertEqual(extract_slug_from_url("https://jobs.lever.co/acme/platform-engineer", "lever"), "acme")
        self.assertEqual(extract_slug_from_url("https://jobs.ashbyhq.com/acme/software-engineer", "ashby"), "acme")

    def test_resolve_slug_via_search_dorking_uses_serper_results(self):
        payload = {"organic": [{"link": "https://jobs.lever.co/acme/platform-engineer"}]}
        with patch(
            "src.python.web_crawler.sources.ats_slug_resolver._request_with_retries",
            return_value=FakeResponse(url=self.config.serper_search_url, payload=payload),
        ), patch(
            "src.python.web_crawler.sources.ats_slug_resolver.validate_slug_via_api",
            return_value=True,
        ):
            slug = resolve_slug_via_search_dorking("Acme", "lever", self.config)

        self.assertEqual(slug, "acme")

    def test_search_dorking_reserves_and_records_success_with_guard(self):
        payload = {"organic": [{"link": "https://jobs.lever.co/acme/platform-engineer"}]}
        guard = FakeSerperGuard()
        with patch(
            "src.python.web_crawler.sources.ats_slug_resolver._request_with_retries",
            return_value=FakeResponse(url=self.config.serper_search_url, payload=payload),
        ), patch(
            "src.python.web_crawler.sources.ats_slug_resolver.validate_slug_via_api",
            return_value=True,
        ):
            slug = resolve_slug_via_search_dorking("Acme", "lever", self.config, guard=guard)

        self.assertEqual(slug, "acme")
        self.assertEqual(guard.reserved, 1)
        self.assertEqual(guard.successes, 1)
        self.assertEqual(guard.failures, 0)

    def test_search_dorking_respects_pre_reserved_call(self):
        payload = {"organic": []}
        guard = FakeSerperGuard()
        with patch(
            "src.python.web_crawler.sources.ats_slug_resolver._request_with_retries",
            return_value=FakeResponse(url=self.config.serper_search_url, payload=payload),
        ):
            slug = resolve_slug_via_search_dorking(
                "Acme", "lever", self.config, guard=guard, call_reserved=True
            )
        self.assertIsNone(slug)
        self.assertEqual(guard.reserved, 0)
        self.assertEqual(guard.successes, 1)

    def test_search_dorking_propagates_guard_denial(self):
        guard = FakeSerperGuard(deny=True)
        with patch(
            "src.python.web_crawler.sources.ats_slug_resolver._request_with_retries",
        ) as request_mock:
            with self.assertRaises(SerperCallDenied):
                resolve_slug_via_search_dorking("Acme", "lever", self.config, guard=guard)
        self.assertEqual(guard.reserved, 1)
        request_mock.assert_not_called()

    def test_search_dorking_records_failure_for_transient_status(self):
        guard = FakeSerperGuard()
        with patch(
            "src.python.web_crawler.sources.ats_slug_resolver._request_with_retries",
            return_value=FakeResponse(
                url=self.config.serper_search_url, payload={}, status_code=429
            ),
        ):
            slug = resolve_slug_via_search_dorking("Acme", "lever", self.config, guard=guard)
        self.assertIsNone(slug)
        self.assertEqual(guard.reserved, 1)
        self.assertEqual(guard.failures, 1)
        self.assertEqual(guard.successes, 0)

    def test_resolve_slug_prefers_board_url_before_search(self):
        with patch(
            "src.python.web_crawler.sources.ats_slug_resolver.validate_slug_via_api",
            return_value=True,
        ), patch(
            "src.python.web_crawler.sources.ats_slug_resolver.resolve_slug_via_search_dorking",
            return_value="should-not-be-used",
        ):
            slug = resolve_slug(
                company_name="Acme",
                provider="lever",
                config=self.config,
                board_url="https://jobs.lever.co/acme/platform-engineer",
            )

        self.assertEqual(slug, "acme")


if __name__ == "__main__":
    unittest.main()
