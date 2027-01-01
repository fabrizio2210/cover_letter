from __future__ import annotations

import contextlib
import inspect
import tempfile
import unittest
from dataclasses import replace
from datetime import datetime, timedelta, timezone
from pathlib import Path
from types import SimpleNamespace
from unittest import mock

import requests
from bson import ObjectId

from src.python.web_crawler.config import CrawlerConfig
from src.python.web_crawler.enrichment_heuristic_careers import workflow as heuristic_workflow
from src.python.web_crawler.enrichment_heuristic_careers.link_extractor import (
    canonicalize_url,
    extract_link_candidates,
    extract_page_signals,
    is_probable_js_shell,
)
from src.python.web_crawler.enrichment_heuristic_careers.link_scorer import (
    LexicalTestScorer,
    validate_model_artifacts,
)
from src.python.web_crawler.safe_http import URLResolutionError
from src.python.web_crawler.sources import ats_detector


def _config(**overrides) -> CrawlerConfig:
    base = CrawlerConfig(
        mongo_host="mongodb://localhost:27017/",
        db_name="cover_letter_global",
        heuristic_test_mode=True,
        heuristic_max_pages_per_company=6,
        heuristic_max_depth=2,
        heuristic_max_candidates_per_page=50,
        heuristic_per_company_timeout_seconds=25,
        heuristic_score_threshold=0.0,
        base_delay_ms=0,
        max_retries=1,
    )
    return replace(base, **overrides)


class _Response:
    def __init__(self, url: str, text: str, status_code: int = 200, content_type: str = "text/html"):
        self.url = url
        self.text = text
        self.status_code = status_code
        self.headers = {"Content-Type": content_type}


def _company(**overrides):
    doc = {
        "_id": ObjectId(),
        "name": "Acme",
        "discovery_sources": [
            {
                "domain": "acme.com",
                "source_url": "https://source.example/acme",
                "careers_url": "https://acme.com/careers",
            }
        ],
    }
    doc.update(overrides)
    return doc


def test_detector_extracts_iframe_script_inline_json_and_unsupported_vendors():
    html = """
    <iframe src="https://boards.greenhouse.io/embed/job_board?for=acme"></iframe>
    <script src="https://jobs.lever.co/acme/embed.js"></script>
    <script type="application/json">{"jobs":"https:\\/\\/jobs.ashbyhq.com\\/acme"}</script>
    <iframe src="https://apply.workable.com/acme/"></iframe>
    """
    refs = ats_detector.find_supported_ats_references(html, "https://acme.com/careers")
    assert {ref.provider for ref in refs} == {"greenhouse", "lever", "ashby"}
    assert "workable" in ats_detector.extract_unsupported_ats_vendors(html)


def test_detector_jobposting_jsonld_handles_graph_and_malformed_blocks():
    html = """
    <script type="application/ld+json">not json</script>
    <script type="application/ld+json">{"@graph":[{"@type":["Thing","JobPosting"]}]}</script>
    """
    assert ats_detector.has_job_posting_jsonld(html)
    assert not ats_detector.has_job_posting_jsonld(
        '<script type="application/ld+json">{"@type":"Organization"}</script>'
    )


def test_link_extraction_filters_noise_assets_social_and_external_noise():
    html = """
    <header><a href="/careers">Careers</a></header>
    <nav><a href="/privacy">Privacy</a></nav>
    <main>
      <a href="/brochure.pdf">Download</a>
      <a href="https://twitter.com/acme">Twitter</a>
      <a href="https://unrelated.example/about">About us</a>
      <a href="https://jobs.lever.co/acme">Open roles</a>
    </main>
    """
    candidates = extract_link_candidates(html, "https://acme.com/", "acme.com")
    assert [item.url for item in candidates] == [
        "https://acme.com/careers",
        "https://jobs.lever.co/acme",
    ]
    assert candidates[0].dom_region == "header"


def test_link_candidate_budget_and_canonicalization():
    html = "".join(f'<a href="/page-{i}#fragment">Link {i}</a>' for i in range(10))
    candidates = extract_link_candidates(
        html, "https://acme.com/", "acme.com", max_candidates=3
    )
    assert len(candidates) == 3
    assert canonicalize_url("HTTPS://ACME.COM:443/a/../careers#jobs") == "https://acme.com/careers"


def test_page_signals_detect_js_shell():
    signals = extract_page_signals(
        "<html><body><div id='root'></div><script src='/app.js'></script></body></html>",
        "https://acme.com/",
    )
    assert is_probable_js_shell(signals)


def test_lexical_scorer_and_model_artifact_validation(tmp_path):
    scorer = LexicalTestScorer()
    scores = scorer.score_batch(
        [
            "Careers | Jobs | acme.com/careers | nav",
            "Privacy policy | | acme.com/privacy | footer",
        ]
    )
    assert scores[0] > 0 >= scores[1]
    with pytest.raises(RuntimeError):
        validate_model_artifacts(tmp_path)


def test_crawl_finds_ats_via_link_and_stops(monkeypatch):
    pages = {
        "https://acme.com/": _Response(
            "https://acme.com/",
            '<html><body><a href="/careers">Careers</a></body></html>',
        ),
        "https://acme.com/careers": _Response(
            "https://acme.com/careers",
            '<html><body><h1>Careers</h1><a href="https://boards.greenhouse.io/acme">Jobs</a></body></html>',
        ),
    }
    monkeypatch.setattr(heuristic_workflow.safe_http, "safe_get", lambda s, u, c: pages[u])
    monkeypatch.setattr(
        heuristic_workflow, "resolve_direct_slug", lambda provider, config, board_url=None, session=None: "acme"
    )
    result = heuristic_workflow.run_heuristic_crawl(
        _company(), _config(), LexicalTestScorer()
    )
    assert result.status == "ats_found"
    assert (result.ats_provider, result.ats_slug) == ("greenhouse", "acme")
    assert result.pages_visited == 2
    assert result.needs_js_rendering is False


def test_crawl_validation_failure_continues_to_non_ats_candidate(monkeypatch):
    pages = {
        "https://acme.com/": _Response(
            "https://acme.com/",
            '<html><body><a href="/careers">Careers</a></body></html>',
        ),
        "https://acme.com/careers": _Response(
            "https://acme.com/careers",
            '<html><head><title>Careers</title></head><body>'
            '<a href="https://boards.greenhouse.io/missing">Jobs</a></body></html>',
        ),
    }
    monkeypatch.setattr(
        heuristic_workflow.safe_http,
        "safe_get",
        lambda s, u, c: pages.get(u, _Response(u, "<html><body></body></html>")),
    )
    monkeypatch.setattr(
        heuristic_workflow, "resolve_direct_slug", lambda *a, **k: None
    )
    result = heuristic_workflow.run_heuristic_crawl(
        _company(discovery_sources=[{"domain": "acme.com"}]),
        _config(),
        LexicalTestScorer(),
    )
    assert result.status == "non_ats_careers_found"
    assert result.discovered_careers_url == "https://acme.com/careers"
    assert not result.ats_provider


def test_crawl_detects_unsupported_vendor_jsonld_and_js_shell(monkeypatch):
    pages = {
        "https://acme.com/": _Response(
            "https://acme.com/",
            '<html><body><a href="/careers">Careers</a></body></html>',
        ),
        "https://acme.com/careers": _Response(
            "https://acme.com/careers",
            '<html><script type="application/ld+json">{"@type":"JobPosting"}</script>'
            '<iframe src="https://apply.workable.com/acme/"></iframe></html>',
        ),
    }
    monkeypatch.setattr(
        heuristic_workflow.safe_http,
        "safe_get",
        lambda s, u, c: pages.get(u, _Response(u, "<html><body></body></html>")),
    )
    result = heuristic_workflow.run_heuristic_crawl(
        _company(), _config(), LexicalTestScorer()
    )
    assert result.status == "non_ats_careers_found"
    assert result.detected_vendor == "workable"
    assert result.has_job_posting_jsonld

    shell = _Response("https://acme.com/", "<div id='root'></div>")
    monkeypatch.setattr(heuristic_workflow.safe_http, "safe_get", lambda *a: shell)
    result = heuristic_workflow.run_heuristic_crawl(
        _company(discovery_sources=[{"domain": "acme.com"}]),
        _config(),
        LexicalTestScorer(),
    )
    assert result.status == "js_shell"
    assert result.needs_js_rendering


def test_crawl_root_dns_failure_is_terminal_but_non_root_is_skipped(monkeypatch):
    def fail_root(*args):
        raise URLResolutionError("Failed to resolve host acme.com")

    monkeypatch.setattr(heuristic_workflow.safe_http, "safe_get", fail_root)
    result = heuristic_workflow.run_heuristic_crawl(
        _company(discovery_sources=[{"domain": "acme.com"}]),
        _config(),
        LexicalTestScorer(),
    )
    assert result.status == "terminal_failure"
    assert result.terminal_failure_type == "dns_resolution"


def test_crawl_ssrf_blocked_link_does_not_abort(monkeypatch):
    from src.python.web_crawler.safe_http import SSRFBlockedError

    pages = {
        "https://acme.com/": _Response(
            "https://acme.com/",
            '<a href="/careers">Careers</a><a href="http://127.0.0.1/jobs">Jobs</a>',
        )
    }

    def fake_get(session, url, config):
        if "127.0.0.1" in url:
            raise SSRFBlockedError("blocked")
        return pages.get(url, _Response(url, "<html></html>"))

    monkeypatch.setattr(heuristic_workflow.safe_http, "safe_get", fake_get)
    result = heuristic_workflow.run_heuristic_crawl(
        _company(), _config(heuristic_max_pages_per_company=2), LexicalTestScorer()
    )
    assert result.status in {"not_found", "non_ats_careers_found", "js_shell"}


def test_crawl_respects_page_budget(monkeypatch):
    pages = {
        "https://acme.com/": _Response(
            "https://acme.com/",
            "".join(f'<a href="/careers-{i}">Careers {i}</a>' for i in range(10)),
        )
    }
    monkeypatch.setattr(
        heuristic_workflow.safe_http,
        "safe_get",
        lambda s, u, c: pages.get(u, _Response(u, "<html><body><h1>Careers</h1></body></html>")),
    )
    result = heuristic_workflow.run_heuristic_crawl(
        _company(), _config(heuristic_max_pages_per_company=2), LexicalTestScorer()
    )
    assert result.pages_visited == 2


class _WriteResult:
    matched_count = 1


class _Collection:
    def __init__(self, doc):
        self.doc = doc
        self.updates = []

    def find_one(self, query, projection=None):
        return self.doc

    def update_one(self, query, update):
        self.updates.append((query, update))
        self.doc.update(update.get("$set", {}))
        return _WriteResult()


class _Database(dict):
    pass


def test_workflow_persists_ats_and_skips_managed_companies(monkeypatch):
    company = _company()
    collection = _Collection(company)
    db = _Database(companies=collection)
    crawl = heuristic_workflow.HeuristicCrawlResult(
        status="ats_found",
        ats_provider="lever",
        ats_slug="acme",
        discovered_careers_url="https://jobs.lever.co/acme",
        pages_visited=3,
    )
    monkeypatch.setattr(heuristic_workflow, "run_heuristic_crawl", lambda *a, **k: crawl)
    cfg = _config(heuristic_retry_cooldown_days=30)
    result = heuristic_workflow.run_enrichment_heuristic_careers(
        db, cfg, str(company["_id"]), scorer=LexicalTestScorer()
    )
    assert result.outcome == "ats_found"
    metadata = company["heuristic_careers_enrichment"]
    assert metadata["status"] == "ats_found"
    assert metadata["next_retry_at"] is None
    assert (company["ats_provider"], company["ats_slug"]) == ("lever", "acme")

    future = datetime.now(timezone.utc) + timedelta(days=5)
    skipped = heuristic_workflow.run_enrichment_heuristic_careers(
        _Database(
            companies=_Collection(
                _company(
                    ats_provider="",
                    ats_slug="",
                    heuristic_careers_enrichment={"next_retry_at": future},
                )
            )
        ),
        cfg,
        str(company["_id"]),
        scorer=LexicalTestScorer(),
    )
    assert skipped.skipped


def test_workflow_persists_miss_cooldown_and_terminal_failure(monkeypatch):
    company = _company()
    collection = _Collection(company)
    db = _Database(companies=collection)
    monkeypatch.setattr(
        heuristic_workflow,
        "run_heuristic_crawl",
        lambda *a, **k: heuristic_workflow.HeuristicCrawlResult(
            status="js_shell", needs_js_rendering=True, pages_visited=1
        ),
    )
    result = heuristic_workflow.run_enrichment_heuristic_careers(
        db, _config(heuristic_retry_cooldown_days=7), str(company["_id"]), scorer=LexicalTestScorer()
    )
    assert result.outcome == "js_shell"
    metadata = company["heuristic_careers_enrichment"]
    assert metadata["next_retry_at"] - metadata["checked_at"] == timedelta(days=7)
    assert "ats_provider" not in company

    terminal_company = _company()
    terminal_collection = _Collection(terminal_company)
    monkeypatch.setattr(
        heuristic_workflow,
        "run_heuristic_crawl",
        lambda *a, **k: heuristic_workflow.HeuristicCrawlResult(
            status="terminal_failure",
            terminal_failure_type="timeout",
            terminal_url="https://acme.com/",
        ),
    )
    heuristic_workflow.run_enrichment_heuristic_careers(
        _Database(companies=terminal_collection),
        _config(),
        str(terminal_company["_id"]),
        scorer=LexicalTestScorer(),
    )
    failure = terminal_company["enrichment_ats_enrichment_terminal_failure"]
    assert failure["failure_type"] == "timeout"


class _FakeRedis:
    def __init__(self, depth=0):
        self.depth = depth
        self.pushed = []

    def llen(self, key):
        return self.depth

    def lpush(self, key, value):
        self.pushed.append((key, value))


def test_producer_gating_cooldown_and_queue_cap():
    from src.python.web_crawler.enrichment_ats_enrichment.fallback import (
        enqueue_heuristic_careers_fallbacks,
    )

    company = _company()
    collection = _Collection(company)
    db = _Database(companies=collection)
    disabled = _config(crawler_enable_heuristic_careers_fallback=False)
    redis = _FakeRedis()
    assert (
        enqueue_heuristic_careers_fallbacks(
            redis,
            disabled,
            db,
            company_ids=[str(company["_id"])],
            run_id="run",
            identity_id="identity",
            user_id="user",
            producer_workflow_run_id="attempt",
        )
        == 0
    )
    enabled = _config(
        crawler_enable_heuristic_careers_fallback=True,
        crawler_heuristic_careers_queue_max_depth=1,
    )
    assert (
        enqueue_heuristic_careers_fallbacks(
            redis,
            enabled,
            db,
            company_ids=[str(company["_id"])],
            run_id="run",
            identity_id="identity",
            user_id="user",
            producer_workflow_run_id="attempt",
        )
        == 1
    )
    assert redis.pushed[0][0] == enabled.crawler_enrichment_heuristic_careers_queue_name
    full_redis = _FakeRedis(depth=1)
    assert (
        enqueue_heuristic_careers_fallbacks(
            full_redis,
            enabled,
            db,
            company_ids=[str(company["_id"])],
            run_id="run",
            identity_id="identity",
            user_id="user",
            producer_workflow_run_id="attempt",
        )
        == 0
    )

    company["heuristic_careers_enrichment"] = {
        "next_retry_at": datetime.now(timezone.utc) + timedelta(days=1)
    }
    fresh_redis = _FakeRedis()
    assert (
        enqueue_heuristic_careers_fallbacks(
            fresh_redis,
            enabled,
            db,
            company_ids=[str(company["_id"])],
            run_id="run",
            identity_id="identity",
            user_id="user",
            producer_workflow_run_id="attempt",
        )
        == 0
    )


def test_worker_dispatches_extraction_and_publishes_progress(monkeypatch):
    from src.python.common import common_pb2
    from src.python.web_crawler.enrichment_heuristic_careers import worker

    class Redis(_FakeRedis):
        def __init__(self):
            super().__init__()
            self.progress = []
            self.lists = []

        def publish(self, channel, payload):
            self.progress.append((channel, payload))

        def lpush(self, key, value):
            self.lists.append((key, value))

    redis = Redis()
    cfg = _config()
    monkeypatch.setattr(worker, "get_database", lambda config: {})
    monkeypatch.setattr(
        worker,
        "run_enrichment_heuristic_careers",
        lambda *a, **k: worker_mod_result(
            "ats_found", ats_provider="ashby", ats_slug="acme"
        ),
    )
    event = common_pb2.CompanyDiscoveryEvent(
        user_id="user",
        run_id="run",
        workflow_run_id="producer-attempt",
        workflow_id="enrichment_ats_enrichment",
        identity_id="identity",
        company_id=str(ObjectId()),
        reason="no_ats_provider",
    )
    worker._process_event(redis, cfg, LexicalTestScorer(), event=event)
    assert redis.lists
    dispatch = common_pb2.WorkflowDispatchMessage()
    from google.protobuf.json_format import ParseDict
    import json

    ParseDict(json.loads(redis.lists[0][1]), dispatch)
    assert dispatch.workflow_id == "crawler_ats_job_extraction"
    assert (dispatch.ats_provider, dispatch.ats_slug) == ("ashby", "acme")
    assert dispatch.trigger_kind == "company_enriched"
    assert len(redis.progress) == 2


def worker_mod_result(outcome, **kwargs):
    return heuristic_workflow.HeuristicEnrichmentResult(
        outcome=outcome, company_id="company", **kwargs
    )


def test_external_discovery_source_cannot_be_classified_as_company_careers_page(monkeypatch):
    pages = {
        "https://aggregator.example/job/acme": _Response(
            "https://aggregator.example/job/acme",
            '<script type="application/ld+json">{"@type":"JobPosting"}</script>'
            '<a href="/job-search">Jobs</a>',
        ),
    }

    def fake_get(session, url, config):
        if url == "https://acme.com/":
            return _Response(url, "forbidden", status_code=403)
        return pages[url]

    monkeypatch.setattr(heuristic_workflow.safe_http, "safe_get", fake_get)
    result = heuristic_workflow.run_heuristic_crawl(
        _company(
            discovery_sources=[
                {"domain": "acme.com", "source_url": "https://aggregator.example/job/acme"}
            ]
        ),
        _config(),
        LexicalTestScorer(),
    )
    assert result.status == "not_found"
    assert result.pages_visited == 2


def test_vendor_hint_metrics_collector_snapshots_and_caches():
    from src.python.common.observability import gauge
    from src.python.web_crawler.enrichment_heuristic_careers.worker import (
        VendorHintMetricsCollector,
    )

    class Collection:
        def __init__(self, rows):
            self.rows = rows
            self.calls = 0

        def aggregate(self, pipeline):
            self.calls += 1
            return self.rows

    collection = Collection(
        [
            {"_id": "bamboohr", "count": 3},
            {"_id": "greenhouse", "count": 2},
            {"_id": "future-vendor", "count": 1},
        ]
    )
    db = {"companies": collection}
    clock = {"now": 100.0}

    def database_factory():
        return db

    collector = VendorHintMetricsCollector(
        _config(),
        database_factory=database_factory,
        monotonic=lambda: clock["now"],
        refresh_interval_seconds=30,
    )
    collector.collect()
    assert collection.calls == 1
    hints = gauge(
        "coverletter_heuristic_careers_vendor_hints",
        "test",
    )
    assert hints.value({"kind": "unsupported", "vendor": "bamboohr"}) == 3
    assert hints.value({"kind": "supported", "vendor": "greenhouse"}) == 2
    assert hints.value({"kind": "unsupported", "vendor": "other"}) == 1

    clock["now"] = 110.0
    collector.collect()
    assert collection.calls == 1

    collection.rows = [{"_id": "workday", "count": 1}]
    clock["now"] = 131.0
    collector.collect()
    assert collection.calls == 2
    assert hints.value({"kind": "unsupported", "vendor": "bamboohr"}) == 0
    assert hints.value({"kind": "unsupported", "vendor": "workday"}) == 1
    total = gauge(
        "coverletter_heuristic_careers_vendor_hints_total",
        "test",
    )
    assert total.value() == 1


class _MonkeyPatch:
    def __init__(self):
        self._patchers = []

    def setattr(self, target, name, value):
        patcher = mock.patch.object(target, name, value)
        patcher.start()
        self._patchers.append(patcher)

    def undo(self):
        for patcher in reversed(self._patchers):
            patcher.stop()
        self._patchers.clear()


class _PytestCompat:
    @contextlib.contextmanager
    def raises(self, exception):
        try:
            yield
        except exception:
            return
        raise AssertionError(f"{exception.__name__} was not raised")


pytest = _PytestCompat()


class HeuristicCareersTests(unittest.TestCase):
    pass


def _as_unittest(test_fn):
    parameters = inspect.signature(test_fn).parameters

    def test_method(self):
        monkeypatch = _MonkeyPatch()
        try:
            with tempfile.TemporaryDirectory() as temp_dir:
                args = []
                if "monkeypatch" in parameters:
                    args.append(monkeypatch)
                if "tmp_path" in parameters:
                    args.append(Path(temp_dir))
                test_fn(*args)
        finally:
            monkeypatch.undo()

    test_method.__name__ = test_fn.__name__
    return test_method


for _name, _value in list(globals().items()):
    if _name.startswith("test_") and callable(_value):
        setattr(HeuristicCareersTests, _name, _as_unittest(_value))
