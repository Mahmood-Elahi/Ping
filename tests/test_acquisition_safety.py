"""End-to-end guards for provider counts, ownership and absence authority."""
import pytest

from src.scraper.company_careers import scanner
from src.scraper.company_careers.adapters import ibm_search
from src.scraper.company_careers.models import AdapterResult, CompanyTarget, JobRecord, SourceScanMetadata
from src.scraper.company_careers.source_health import finalize_source_scan
from tests import test_static_html_adapter as html
from tests import test_waymo_greenhouse as gh
from tests import test_phase4_adp_browser_protocol as workforce


def scan(target, session):
    return scanner.CompanyCareersScanner(
        targets=[target], session=session, parent_source_mappings=[],
    ).scan().results[0]


class Search:
    status_code = 200
    url = ibm_search.SEARCH_URL

    def __init__(self, *pages):
        self.pages = iter(pages)

    def post(self, url, **options):
        assert url == self.url and options["allow_redirects"] is False
        self.total, self.ids = next(self.pages)
        return self

    def json(self):
        return {"hits": {"total": self.total, "hits": [
            {"_source": {"title": "Engineering intern", "url":
                         f"https://careers.ibm.com/careers/JobDetail?jobId={identifier}"}}
            for identifier in self.ids
        ]}}


@pytest.mark.parametrize("total,ids", [
    (7, [1]), (7, []), (2, [1, 1]), (True, [1]), (-1, []),
    (1, ["1&jobId=2"]), (0, [1]), (1, ["unknown"]),
])
def test_invalid_search_window_cannot_publish_or_remove_owners(total, ids):
    result = scan(CompanyTarget(name="HashiCorp", platform="ibm_search"), Search((total, ids)))
    assert result.scan_state == "failed" and not result.authoritative_for_absence
    assert not result.jobs and not result.inventory_items
    if total == 7:
        assert result.total_available == 7 and result.pagination_evidence_conflicting


@pytest.mark.parametrize("total", [None, 1, {"relation": "gte", "value": 1}, {"relation": "eq", "value": 1}])
def test_search_coverage_does_not_establish_subsidiary_ownership(total):
    result = scan(CompanyTarget(name="HashiCorp", platform="ibm_search"), Search((total, [1])))
    assert result.scan_state == "incomplete" and not result.authoritative_for_absence
    assert not result.jobs and not result.inventory_items


def test_search_total_cannot_drift(monkeypatch):
    monkeypatch.setattr(ibm_search, "PAGE_SIZE", 1)
    result = scan(CompanyTarget(name="IBM", platform="ibm_search"), Search((2, [1]), (3, [2])))
    assert result.scan_state == "failed" and not result.authoritative_for_absence


@pytest.mark.parametrize("negative", [
    dict(source_identity_status="unproven"), dict(host_remained_approved=False),
    dict(terminal_page_fully_processed=False), dict(stop_reason="repeated_page"),
    dict(safety_limit_reached=True, stop_reason="post_filter_safety_limit_reached"),
    dict(total_available=True), dict(repeated_stable_ids=True), dict(response_truncated=True),
    dict(scope_unproven=True), dict(html_truncated=True),
])
def test_matching_count_cannot_override_contradictions(negative):
    observations = SourceScanMetadata(
        scan_complete=True, source_identity_status="validated", total_available=1,
        authoritative_total_present=True, terminal_page_observed=True,
        terminal_evidence_type="explicit_final_page",
    )
    observations.update(negative)
    finalize_source_scan(observations, jobs_collected=1)
    assert not observations["scan_complete"] and not observations["inventory_complete"]


@pytest.mark.parametrize("company,scope", [("Different", "default"), ("Example", "other")])
def test_explicit_job_owner_mismatch_is_not_relabelled(monkeypatch, company, scope):
    job = JobRecord("1", "Engineer", company, "", "https://example.invalid/1", "", "test", source_scope=scope)
    output = AdapterResult([job], SourceScanMetadata(
        scan_complete=True, source_identity_status="validated", total_available=1,
        authoritative_total_present=True,
    ))
    monkeypatch.setitem(scanner.ADAPTERS, "fixture", lambda *_: output)
    result = scan(CompanyTarget(name="Example", platform="fixture"), Search())
    assert result.scan_state == "failed" and not result.jobs and not result.authoritative_for_absence


def test_declared_html_total_survives_single_collection_claim():
    body = html.page(html.card(), "<p class='pagination'>Results 1 - 1 of 7</p>")
    result = scan(html.target(single_page_collection=True),
                  html.Session(html.Response(body.replace("<title>Jobs", "<title>Example Jobs"))))
    assert result.total_available == 7 and not result.authoritative_for_absence


def test_greenhouse_empty_board_conflicting_with_metadata():
    session = gh.StreamingSession([gh.StreamingResponse({"jobs": [], "meta": {"total": 1}})])
    result = scan(CompanyTarget(name="Example", platform="greenhouse", slug="example"), session)
    assert result.total_available == 1 and result.pagination_evidence_conflicting
    assert not result.authoritative_for_absence


def test_sparse_adp_listing_stops_before_hydration():
    session = workforce.Session(gets=[
        workforce.identity(), workforce.wfn_page([workforce.wfn_item()] * 9, total=27),
    ])
    result = scan(workforce.wfn_target(protocol_request_budget=20), session)
    assert result.total_available == 27 and result.pagination_evidence_conflicting
    assert not result.authoritative_for_absence and not result.jobs


@pytest.mark.parametrize("extra", [
    {"hasMore": True}, {"pagination": {"nextCursor": "opaque"}}, {"meta": {"totalCount": 3}},
])
@pytest.mark.parametrize("platform", ["ashby", "greenhouse"])
def test_atomic_collection_rejects_unresolved_continuation_and_partial_counts(platform, extra):
    session = gh.StreamingSession([gh.StreamingResponse({"jobs": [], **extra})])
    result = scan(CompanyTarget(name="Example", platform=platform, slug="example"), session)
    assert result.scan_state == "failed" and result.pagination_evidence_conflicting
    assert not result.authoritative_for_absence


def test_generic_heading_is_not_employer_evidence():
    body = html.page(html.card()).replace("<title>Jobs", "<title>Job Search")
    target = html.target(single_page_collection=True, identity_regex="Example|Job Search")
    result = scan(target, html.Session(html.Response(body)))
    assert result.source_identity_status == "unproven" and not result.authoritative_for_absence


def test_meta_empty_terminal_cannot_contradict_declared_query_total(monkeypatch):
    from src.scraper.company_careers.adapters import meta
    monkeypatch.setattr(meta, "_fetch_search_context", lambda *_args, **_kwargs: {})
    monkeypatch.setattr(meta, "_fetch_results_page", lambda *_args, **_kwargs: {
        "data": {"job_search_with_featured_jobs": {"all_jobs": [], "total": 7, "hasMore": False}}
    })
    result = scan(CompanyTarget(name="Meta", platform="meta", max_pages=1, search_terms=["intern"]), Search())
    assert result.pagination_evidence_conflicting and not result.authoritative_for_absence
