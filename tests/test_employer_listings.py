"""Employer-hosted listings must never inherit authority from the linked ATS."""

import json
from dataclasses import replace
from datetime import datetime, timedelta, timezone

import pytest

from src.scraper.company_careers.adapters import ashby, phenom
from src.scraper.company_careers.freshness import (
    empty_freshness_state, load_freshness_config, reconcile_lifecycle, stable_job_key,
)
from src.scraper.company_careers.models import AdapterError, CompanyTarget
from src.scraper.company_careers.scanner import CompanyCareersScanner
from tests.test_phenom import FakeResponse, FakeSession, html_response, page


def corporate():
    return CompanyTarget(
        name="Ouster", platform="ashby", slug="Ouster", endpoint_variant="ouster_initial_jobs",
        inventory_authority="discovery_only", careers_url="https://ouster.com/company/careers",
        endpoint_url="https://ouster.com/company/careers", search_url="https://jobs.ashbyhq.com/Ouster",
        allowed_source_hosts=["ouster.com"], allowed_apply_hosts=["jobs.ashbyhq.com"],
        max_jobs=100, max_pages=1,
    )


def snapshot(count=1, **changes):
    uid = "12345678-1234-1234-1234-123456789abc"
    row = dict(id=uid, title="Engineer", location="Ottawa", onSiteForm={"ignored": True},
               applyUrl=f"https://jobs.ashbyhq.com/Ouster/{uid}/application")
    row.update(changes)
    section = {"_type": "ouster.pageBuilder.section.openJobPositions", "initialJobs": [row] * count}
    data = {"props": {"pageProps": {"sections": [{"sectionContent": section}]}},
            "query": {"uri": ["company", "careers"]}, "locale": "en", "isFallback": False}
    return FakeResponse(
        '<link rel="canonical" href="https://ouster.com/company/careers">'
        '<a href="https://jobs.ashbyhq.com/Ouster">Open positions</a>'
        f'<script type="application/json" id="__NEXT_DATA__">{json.dumps(data)}</script>'
    )


def linked():
    return CompanyTarget(
        name="OMERS", platform="phenom", endpoint_variant="workday_linked_discovery",
        inventory_authority="discovery_only", tenant="omers", site_id="OMERS_External",
        ref_num="OMEOMECA", locale="en_ca", careers_url="https://careers.omers.com/ca/en",
        search_url="https://careers.omers.com/ca/en/search-results",
        allowed_apply_hosts=["omers.wd3.myworkdayjobs.com"], max_pages=5, max_jobs=50,
    )


def listing(ids=(1,), *, total=None, offset=0, query="", groups=None, **changes):
    rows = []
    for i in ids:
        url = f"https://omers.wd3.myworkdayjobs.com/OMERS_External/job/City/Engineer_JR-{i}-1/apply"
        row = dict(reqId=f"JR-{i}", jobId=f"JR-{i}", applyUrl=url, title="Engineer",
                   locale="en_CA", siteType="external", jobVisibility=["external"],
                   visibilityType="External", omersOrOxford="Oxford Properties")
        row.update(changes)
        rows.append(row)
    location = dict(placeVal="", place_id="", latitude="", longitude="")
    search = page(rows, total, data_overrides={"locationData": location})
    if groups is None:
        groups = {"Oxford Properties": search["totalHits"]}
    search["data"]["aggregations"] = [{"field": "businessGroup", "value": groups}]
    search["eid"] = dict(searchType="allJobs", query=query)
    response = html_response(search, ref_num="OMEOMECA", locale="en_ca",
                             base_domain="https://careers.omers.com")
    response.text = response.text.replace("https://careers.example.com/us/en/", linked().careers_url + "/")
    response.text = response.text.replace('"from":"0"', f'"from":"{offset}"')
    return response


def scan(target, *responses):
    session = FakeSession(responses)
    result, = CompanyCareersScanner(targets=[target], session=session, parent_source_mappings=[]).scan().results
    assert not result.authoritative_for_absence
    assert len(session.calls) == len(responses)
    assert all(call[1]["allow_redirects"] is False for call in session.calls)
    return result


def test_corporate_snapshot_shares_exact_ashby_key_without_claiming_total():
    result = scan(corporate(), snapshot())
    job, = result.normalized_jobs
    assert result.total_available is None
    assert job.source == "ashby:Ouster" and job.url == f"https://jobs.ashbyhq.com/Ouster/{job.job_id}"
    assert "onSiteForm" not in job.raw_metadata
    assert result.source_health_code == "healthy_discovery_only"


@pytest.mark.parametrize("response", [
    snapshot(0), snapshot(2), snapshot(isListed=False), snapshot(isConfidential=True),
    snapshot(location=""), snapshot(id="bad"), snapshot(applyUrl="https://jobs.ashbyhq.com/other"),
    snapshot(id="aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"),
    FakeResponse(snapshot().text.replace("/Ouster", "/ouster", 1)),
    FakeResponse(snapshot().text.replace('"en"', '"fr"')),
])
def test_corporate_rejects_unproven_positives(response):
    assert not scan(corporate(), response).normalized_jobs


@pytest.mark.parametrize("target,fetch", [(corporate(), ashby.fetch_jobs), (linked(), phenom.fetch_jobs)])
def test_no_authority_upgrade_or_scope_change(target, fetch):
    for change in (dict(inventory_authority="authoritative"), dict(source_scope="campus"),
                   dict(name="Parent"), dict(allowed_apply_hosts=["example.org"])):
        session = FakeSession([])
        with pytest.raises(AdapterError):
            fetch(session, replace(target, **change))
        assert not session.calls


@pytest.mark.parametrize("response", [
    listing([]), listing([1], total=2), listing([1, 1]), listing(offset=20), listing(query="engineering"),
    listing(groups={"OMERS": 1}), listing(groups={"Oxford Properties": True}),
    listing(groups={"Oxford Properties": 2}), listing(groups={}),
    listing(omersOrOxford="Unreviewed"), listing(jobVisibility=["internal"]), listing(jobId="JR-2"),
    listing(applyUrl="https://omers.wd3.myworkdayjobs.com/Other/job/City/Engineer_JR-1/apply"),
    listing(applyUrl="https://omers.wd3.myworkdayjobs.com/OMERS_External/job/City/Engineer_JR-9/apply"),
    FakeResponse(status_code=429), FakeResponse(listing().text, headers={"Retry-After": "3600"}),
])
def test_linked_listing_stops_on_invalid_evidence(response):
    assert not scan(linked(), response).normalized_jobs


@pytest.mark.parametrize("target,response", [(corporate(), snapshot()), (linked(), listing())])
def test_redirect_and_byte_limits(target, response):
    response.history = [object()]
    assert not scan(target, response).normalized_jobs
    response.history = []
    assert not scan(replace(target, max_response_bytes=10), response).normalized_jobs


def test_linked_windows_do_not_merge_mutation_or_exceed_bound(monkeypatch):
    monkeypatch.setattr(phenom.time, "sleep", lambda _: None)
    first = listing(range(10), total=11)
    result = scan(linked(), first, listing([10], total=11, offset=10))
    assert len(result.normalized_jobs) == result.total_available == 11
    for last in [listing([9], total=11, offset=10), listing([10, 11], total=12, offset=10)]:
        result = scan(linked(), first, last)
        assert len(result.normalized_jobs) <= 10
        assert all(not j.job_id.endswith(":JR-10") for j in result.normalized_jobs)
    assert len(scan(replace(linked(), max_pages=1), first).normalized_jobs) == 10


@pytest.mark.parametrize("target,response,source", [
    (corporate(), snapshot(), "static_html:ouster.applytojob.com"),
    (linked(), listing(), "workday:omers"),
])
def test_discovery_never_rekeys_or_closes_the_incumbent(target, response, source):
    result = scan(target, response)
    new, = result.normalized_jobs
    old = replace(new, source=source, job_id="legacy", url="https://example.org/legacy", raw_metadata={})
    assert not new.cross_source_equivalence and stable_job_key(old) != stable_job_key(new)
    config = load_freshness_config()
    state = empty_freshness_state()
    for day, jobs in enumerate(([old], [new], [new])):
        state = reconcile_lifecycle(
            jobs, state, complete_companies=(), config=config,
            as_of=datetime(2026, 12, 1, tzinfo=timezone.utc) + timedelta(days=day),
        ).state
        prior = state["jobs"][stable_job_key(old)]
        assert prior["lifecycle_status"] == "active" and not prior["missing_scan_count"]
        assert prior["first_seen_at"] == "2026-12-01T00:00:00Z"
    assert len(state["jobs"]) == 2


def counted_page(index, total, ids, width=2, extra=""):
    from tests.test_ats_adapter_expansion_v2_batch_b import Response

    cards = "".join(
        f'<a data-job-id="{i}" href="/job/city/role/77/{i}"><h2>Engineer</h2>'
        '<span class="job-location">Ottawa</span></a>' for i in ids
    )
    pages = (total + width - 1) // width
    link = f'<a class="next" href="?p={index+1}">Next</a>' if index < pages else ""
    return Response(
        f'<title>Example Networks</title><section id="search-results" data-current-page="{index}" '
        f'data-total-results="{total}" data-total-job-results="{total}" data-total-pages="{pages}" '
        f'data-records-per-page="{width}">{cards}</section>{link}{extra}',
        url="https://jobs.example.test/search-jobs/" + (f"?p={index}" if index > 1 else ""),
    )


@pytest.mark.parametrize("pages,expected", [
    ([counted_page(1, 3, [1, 2]), counted_page(2, 3, [3])], True),
    ([counted_page(1, 3, [1]), counted_page(2, 3, [2, 3])], False),
    ([counted_page(1, 3, [1, 2]), counted_page(2, 4, [3, 4])], False),
    ([counted_page(1, 1, [1], extra='<a class="next" href="?p=2">Next</a>')], False),
    ([counted_page(1, 1, [1], extra='<nav class="pagination">1-1 of 4 jobs</nav>')], False),
    ([counted_page(1, 1, [1], extra='<div id="search-results"></div>')], False),
])
def test_radancy_counted_windows_must_reconcile(monkeypatch, pages, expected):
    from src.scraper.company_careers.adapters import talentbrew
    from tests.test_ats_adapter_expansion_v2_batch_b import Session, talentbrew_target

    monkeypatch.setattr(talentbrew.time, "sleep", lambda _: None)
    session = Session(pages)
    result, = CompanyCareersScanner(
        targets=[talentbrew_target()], session=session, parent_source_mappings=[],
    ).scan().results
    assert result.authoritative_for_absence is expected, result.error
    assert all(not options["allow_redirects"] for _, options in session.calls)


def test_ouster_api_preserves_corporate_keys_and_stops_on_contradictions():
    from tests.test_current_twenty_source_recovery import Response, Session, ashby_row

    target = replace(corporate(), endpoint_url=ashby.OUSTER_API,
                     allowed_source_hosts=["api.ashbyhq.com"], endpoint_variant="posting_api_v1")
    row = ashby_row("Ouster")
    positive, = scan(corporate(), snapshot(id=row["id"], applyUrl=row["applyUrl"],
                                            location=row["location"])).normalized_jobs
    for data, accepted in [
        ({"jobs": [row]}, True), ({"jobs": []}, False),
        ({"jobs": [row], "next": "more"}, False),
        ({"jobs": [dict(row, isConfidential=True)]}, False),
        ({"jobs": [dict(row, isListed=False)]}, False),
        ({"jobs": [dict(row, location="")]}, False),
        ({"jobs": [dict(row, applyUrl=row["applyUrl"].replace("/Ouster/", "/ouster/"))]}, False),
    ]:
        response = Response(dict(data, apiVersion="1"), url=target.endpoint_url, content_type="application/json")
        result = scan(target, response)
        assert bool(result.normalized_jobs) == accepted
        if accepted:
            job, = result.normalized_jobs
            assert stable_job_key(job) == stable_job_key(positive)
            assert job.url == positive.url
    session = Session([])
    with pytest.raises(AdapterError):
        ashby.fetch_jobs(session, replace(target, inventory_authority="authoritative"))
    assert not session.calls


def test_equal_total_does_not_hide_moving_employer_facets(monkeypatch):
    monkeypatch.setattr(phenom.time, "sleep", lambda _: None)
    before = listing(range(10), total=11, groups={"OMERS": 1, "Oxford Properties": 10})
    after = listing([10], total=11, offset=10, groups={"Oxford Properties": 11})
    assert not scan(linked(), before, after).normalized_jobs
