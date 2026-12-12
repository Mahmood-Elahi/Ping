from dataclasses import asdict
from hashlib import sha256
import json
from pathlib import Path
import subprocess

import pytest

from scripts import validate_certified_recovery_activation as activation
from scripts.prepare_workday_admission_profile import prepare
from src.scraper.company_careers.adapters import atlassian, eightfold, icims
from src.scraper.company_careers.adapters import sap_successfactors as sf
from src.scraper.company_careers import registry
from src.scraper.company_careers.registry import load_target_companies
from src.scraper.company_careers.scanner import CompanyCareersScanner
from src.scraper.company_careers.source_cooldown import source_health_key
from tests import test_eightfold as eightfold_fixture
from tests import test_icims_adapter as icims_fixture
from tests import test_batch10_recovery as dayforce_fixture
from tests import test_batch8_recovery as shopify_fixture
from tests import test_sap_successfactors as sap_fixture
from tests import test_workday_admission as workday_fixture
from tests.test_phase4_workday_protocol import DatasetSession
from tests.test_phase6_greenhouse_contract import Response as GreenhouseResponse
from tests.test_phase6_greenhouse_contract import Session as GreenhouseSession
from tests.test_phase6_greenhouse_contract import detail, listing


REPORTS = Path(__file__).resolve().parents[1] / "reports/sustained-coverage-recovery"


@pytest.fixture(scope="module")
def candidate():
    return {t.name: t for t in load_target_companies(str(REPORTS / "portfolio/candidates.yaml"))}


@pytest.mark.parametrize("name,route", (
    ("Nvidia", "nvidia.wd5.myworkdayjobs.com/wday/cxs/nvidia/NVIDIAExternalCareerSite/jobs"),
    ("Johnson Electric", "johnsonelectric.wd3.myworkdayjobs.com/wday/cxs/johnsonelectric/Career_JE/jobs"),
    ("BlackBerry/QNX", "bb.wd3.myworkdayjobs.com/wday/cxs/bb/QNX/jobs"),
    ("Valeo", "valeo.wd3.myworkdayjobs.com/wday/cxs/valeo/valeo_jobs/jobs"),
    ("Samsung Electronics", "sec.wd3.myworkdayjobs.com/wday/cxs/sec/Samsung_Careers/jobs"),
    ("EllisDon", "ellisdon.wd3.myworkdayjobs.com/wday/cxs/ellisdon/Ellis-Don/jobs"),
    ("Sierra Space", "sierraspace.wd1.myworkdayjobs.com/wday/cxs/sierraspace/Sierra_Space_External_Career_Site/jobs"),
))
def test_exact_workday_candidate_uses_bound_route_and_terminal(candidate, name, route):
    session = DatasetSession(11)
    result, = CompanyCareersScanner(targets=[candidate[name]], session=session).scan().results
    assert result.authoritative_for_absence and result.total_available == 11
    assert [url for url, _ in session.post_calls] == ["https://" + route]


def test_chemelex_candidate_requires_same_board_and_exact_total(candidate):
    session = dayforce_fixture.Session(
        [dayforce_fixture.dayforce_shell(), dayforce_fixture.Response({"csrfToken": "a" * 64})],
        [dayforce_fixture.dayforce_page(1, 25), dayforce_fixture.dayforce_page(26, 25),
         dayforce_fixture.dayforce_page(51, 21)],
    )
    result, = CompanyCareersScanner(targets=[candidate["Chemelex"]], session=session).scan().results
    assert result.authoritative_for_absence
    assert result.inventory_items_collected == result.total_available == 71


def test_spacex_candidate_validates_full_board_after_same_contract_byte_increase(candidate):
    url = "https://boards.greenhouse.io/spacex/jobs/1?gh_jid=1"
    payload = {"jobs": [listing(absolute_url=url)], "fixture_padding": "x" * 3_100_000}
    detail_payload = detail(absolute_url=url)
    session = GreenhouseSession([GreenhouseResponse(payload), GreenhouseResponse(detail_payload)])
    result, = CompanyCareersScanner(targets=[candidate["SpaceX"]], session=session).scan().results
    assert result.authoritative_for_absence
    assert result.inventory_items_collected == 1
    assert candidate["SpaceX"].max_response_bytes == 5_000_000

    for invalid in (url.replace("spacex", "foreign"), url.replace("gh_jid=1", "gh_jid=2"), url + "&extra=1"):
        foreign = GreenhouseSession([GreenhouseResponse({"jobs": [listing(absolute_url=invalid)]})])
        result, = CompanyCareersScanner(targets=[candidate["SpaceX"]], session=foreign).scan().results
        assert not result.authoritative_for_absence


@pytest.mark.parametrize("defect", [None, "count", "duplicate", "foreign", "gateway", "next", "different_entry"])
def test_shopify_counts_exact_embedded_roles_and_checks_visible_prefix(candidate, defect):
    first, second = shopify_fixture.POSTING_ID, shopify_fixture.ATS_JOB_ID
    paths = [f"/careers/engineer_{first}", f"/careers/designer_{second}"]
    role_route = shopify_fixture.route()
    del role_route["jobPostingsWithJobs"]
    role_route["isCareersUplift"] = True
    role_route["roles"] = [
        {"id": job_id, "href": path, "title": "Fixture role", "location": "Canada"}
        for job_id, path in zip((first, second), paths)
    ]
    if defect == "duplicate":
        role_route["roles"][1] = role_route["roles"][0]
    if defect == "foreign":
        role_route["roles"][1]["href"] = "https://foreign.test" + paths[1]
    count = "3" if defect == "count" else "2"
    control_id = "other" if defect == "gateway" else "fixture-results"
    visible = paths[1] if defect == "different_entry" else paths[0]
    next_link = '<link rel="next" href="?page=2">' if defect == "next" else ""
    document = f'''<html><head><link rel="canonical" href="https://www.shopify.com/careers">{next_link}</head>
    <body><section id="find-your-quest"><p role="status" aria-atomic="true">{count} roles</p>
    <div id="fixture-results"><a href="{visible}">Fixture role</a></div>
    <button type="button" aria-controls="{control_id}">Load more</button></section>
    {shopify_fixture.page(role_route)}</body></html>'''
    session = shopify_fixture.Session(shopify_fixture.Response(document))
    result, = CompanyCareersScanner(targets=[candidate["Shopify"]], session=session).scan().results
    assert result.authoritative_for_absence is (defect is None)
    if defect is None:
        assert result.inventory_items_collected == result.total_available == 2
        assert result.terminal_evidence_type == "authoritative_total"


@pytest.mark.parametrize("host", ["globalcareers-atlassian.icims.com", "globalmobility-careers-atlassian.icims.com"])
@pytest.mark.parametrize("defect", [None, "missing_pair", "other_id", "other_path", "extra_query"])
def test_atlassian_regional_apply_url_requires_exact_corroborating_listing(host, defect):
    portal = f"https://{host}/jobs/123/engineer/job"
    apply = portal + "?mode=apply"
    if defect == "missing_pair":
        portal = None
    elif defect == "other_id":
        portal = portal.replace("/123/", "/124/")
    elif defect == "other_path":
        portal = portal.replace("/engineer/", "/developer/")
    elif defect == "extra_query":
        apply += "&extra=1"
    response = icims_fixture.Response([{
        "id": "123", "title": "Engineer", "locations": ["Canada"], "applyUrl": apply,
        "portalJobPost": {"portalUrl": portal},
    }])
    response.url = atlassian.LISTINGS_URL
    target = load_target_companies(apply_reliability_repairs=True)
    target, = [source for source in target if source.name == "Atlassian"]
    result, = CompanyCareersScanner(targets=[target], session=icims_fixture.Session([response])).scan().results
    assert result.authoritative_for_absence is (defect is None)


def test_deliveroo_receipt_covers_exact_candidate():
    payload = json.loads((REPORTS / "portfolio/bounded-results.json").read_text())
    receipt, = [source for source in payload["sources"] if source["company"] == "Deliveroo"]
    assert receipt["canary_outcome"] == "PASS_COMPLETE"
    assert receipt["unique_stable_ids"] == receipt["unique_canonical_urls"] == receipt["total_available"] == 208
    assert receipt["request_budget_respected"] and receipt["requests_started"] == 11


def test_applied_activation_matches_reviews_and_leaves_other_sources_intact(tmp_path, monkeypatch, candidate):
    config = tmp_path / "config"
    config.mkdir()
    registry_path, overlay_path = (config / Path(path).name for path in (
        registry.DEFAULT_REGISTRY_PATH, registry.DEFAULT_RELIABILITY_REPAIRS_PATH,
    ))
    active_files = {}
    for original, relative_path, copy in (
        (registry.DEFAULT_REGISTRY_PATH, activation.REGISTRY, registry_path),
        (registry.DEFAULT_RELIABILITY_REPAIRS_PATH, "config/company_careers_reliability_repairs_v1.yaml", overlay_path),
    ):
        raw = Path(original).read_bytes()
        previous = activation.before_portfolio_activation(relative_path, raw)
        assert previous != raw
        assert activation.before_portfolio_activation(relative_path, raw + b"\n") == raw + b"\n"
        active = activation.before_canada_revision(relative_path, raw)
        active_files[copy] = (active, previous)
        copy.write_bytes(active)
    monkeypatch.setattr(registry, "DEFAULT_REGISTRY_PATH", str(registry_path))
    monkeypatch.setattr(registry, "DEFAULT_RELIABILITY_REPAIRS_PATH", str(overlay_path))

    def roster():
        return {target.source_scope_key: target for target in load_target_companies(
            str(registry_path), apply_reliability_repairs=True,
        )}

    applied = roster()
    for path, (_, previous) in active_files.items():
        path.write_bytes(previous)
    baseline = roster()
    staged = ("deliveroo", "twilio", "spacex", "shopify")
    for name in staged:
        patch = REPORTS / f"portfolio/{name}-activation.patch"
        subprocess.run(["git", "apply", str(patch)], cwd=tmp_path, check=True)
    patched = roster()
    assert {key for key in patched if patched[key] != applied[key]} == {"imperial oil::default"}
    assert patched["imperial oil::default"].platform == "static_html"
    assert applied["imperial oil::default"].platform == "manual_review"
    assert all(
        path.read_bytes() == activation.before_manual_review(relative_path, active_files[path][0])
        for path, relative_path in (
            (registry_path, activation.REGISTRY),
            (overlay_path, "config/company_careers_reliability_repairs_v1.yaml"),
        )
    )
    assert len(baseline) == len(patched) == 533
    assert {key for key in baseline if baseline[key] != patched[key]} == {f"{name}::default" for name in staged}

    deliveroo, = load_target_companies(str(REPORTS.parent / "recovery-2026-11-25/deliveroo-candidate.yaml"))
    assert patched["deliveroo::default"] == deliveroo
    assert patched["twilio::default"] == candidate["Twilio"]
    receipt = json.loads((REPORTS / "portfolio/bounded-results.json").read_text())["twilio_strict_candidate"]
    payload = json.dumps(asdict(patched["twilio::default"]), sort_keys=True, separators=(",", ":")).encode()
    assert receipt["target_sha256"] == sha256(payload).hexdigest()
    assert receipt["source_key"] == source_health_key(patched["twilio::default"])
    assert receipt["combined_requests"] == 43 and receipt["canary_outcome"] == "PASS_COMPLETE"

    additional = json.loads((REPORTS / "portfolio/additional-bounded-results.json").read_text())
    for name in ("SpaceX", "Shopify"):
        target = patched[f"{name.casefold()}::default"]
        receipt = additional[f"{name} revised candidate"]
        assert target == candidate[name]
        payload = json.dumps(asdict(target), sort_keys=True, separators=(",", ":")).encode()
        assert receipt["candidate_sha256"] == sha256(payload).hexdigest()
        assert receipt["candidate_source_key"] == source_health_key(target)
        assert receipt["canary_outcome"] == "PASS_COMPLETE"
        assert receipt["terminal_evidence_valid"] and receipt["authoritative_for_absence"]

    for name in reversed(staged):
        patch = REPORTS / f"portfolio/{name}-activation.patch"
        subprocess.run(["git", "apply", "-R", str(patch)], cwd=tmp_path, check=True)
    assert roster() == baseline


def test_eightfold_restarts_after_repeated_page_with_changed_total(monkeypatch):
    fixture = eightfold_fixture
    first = [fixture.position(i) for i in range(1, 11)]
    session = fixture.FakeSession([
        fixture.FakeResponse(fixture.payload(first, count=31)),
        fixture.FakeResponse(fixture.payload(first, count=30)),
        fixture.FakeResponse(fixture.payload([fixture.position(50)], count=1)),
    ])
    monkeypatch.setattr(eightfold.time, "sleep", lambda _: None)
    result = eightfold.fetch_jobs(session, fixture.target())

    assert result.scan["scan_complete"]
    assert len(result.jobs) == 1
    assert result.scan["first_traversal_mutation"]["overlapping_ids"] == 10
    assert result.scan["total_pages_requested_across_traversals"] == 3


def test_icims_restarts_after_repeated_page_with_changed_total(monkeypatch):
    fixture = icims_fixture
    first = (fixture.item("101"), fixture.item("102"))
    session = fixture.Session([
        fixture.page(*first, total=5), fixture.page(*first, total=4),
        fixture.page(fixture.item("201"), total=1),
    ])
    monkeypatch.setattr(icims.time, "sleep", lambda _: None)
    result = icims.fetch_jobs(session, fixture.target())

    assert result.scan["scan_complete"]
    assert [job.raw_metadata["external_job_id"] for job in result.jobs] == ["201"]
    assert result.scan["first_traversal_mutation"]["overlapping_ids"] == 2
    assert result.scan["total_pages_requested_across_traversals"] == 3


@pytest.mark.parametrize("defect", [None, "unindexed", "next", "visible_zero", "rejected", "script_only"])
def test_icims_exact_one_page_header_proves_terminal_without_following_an_empty_page(defect):
    scope = "https://jobs.example.com/jobs/search?hashed=123"
    header = '''<div class="iCIMS_SearchResultsHeader"><h2 class="iCIMS_SubHeader_Jobs">
      Search Results Page 1 of 1</h2></div>'''
    cards = '''<ul class="iCIMS_JobsList"><li class="iCIMS_JobCardItem">
      <div class="title"><a href="https://apply.example.com/jobs/101/engineer/job"><h3>Engineer</h3></a></div>
      </li></ul>'''
    if defect == "rejected":
        cards = cards.replace("apply.example.com", "foreign.example.com")
    if defect == "script_only":
        header = cards = ""
    if defect == "next":
        header += '<link rel="next" href="https://jobs.example.com/jobs/search?hashed=123&pr=1">'
    if defect == "visible_zero":
        header += '<p>No jobs found</p>'
    response = icims_fixture.Response(
        text=f'<html><head><script>var emptyLabel = "No jobs found";</script></head><body>{header}{cards}</body></html>',
        content_type="text/html",
    )
    response.url = scope if defect == "unindexed" else scope + "&pr=0"
    session = icims_fixture.Session([response])
    target = icims_fixture.target(
        endpoint_variant=icims.LEGACY_HTML, endpoint_url=None, search_url=scope, page_size=20, max_pages=1,
    )
    result, = CompanyCareersScanner(targets=[target], session=session).scan().results
    assert result.authoritative_for_absence is (defect is None)
    if defect is None:
        assert result.inventory_items_collected == result.total_available == 1
        assert result.terminal_evidence_type == "terminal_page"


def test_reviewed_sap_restart_preserves_existing_budget(monkeypatch):
    fixture = sap_fixture
    first = [fixture.table_job(i) for i in range(1, 26)]
    session = fixture.FakeSession([
        fixture.FakeResponse(fixture.table_html(first, total=51, next_offset=25)),
        fixture.FakeResponse(fixture.table_html(first, total=50, offset=25)),
        fixture.FakeResponse(fixture.table_html([fixture.table_job(101)], total=1)),
    ])
    monkeypatch.setattr(sf.time, "sleep", lambda _: None)
    result = sf._fetch_reviewed_jobs(session, fixture.target(max_pages=3, protocol_request_budget=3))

    assert result.scan["scan_complete"]
    assert len(result.jobs) == 1
    assert result.scan["first_traversal_mutation"]["overlapping_ids"] == 25
    assert result.scan["requests_used"] == 3


def test_profile_preparation_excludes_dispatch_and_protects_complete_board_load():
    receipts = json.loads((REPORTS / "workday-telemetry-review.json").read_text())
    bounds = dict(lane_posts=30, probe_posts=5, unknown_board_posts=2)
    with pytest.raises(ValueError, match="Two distinct"):
        prepare(receipts, {}, **bounds)

    copy = {**next(run for run in receipts if run["trigger"] == "schedule"), "run_id": 999}
    proposed = prepare([*receipts, copy], {"workday:historical:fixture": 1}, **bounds)
    assert len(proposed["reviewed_scheduled_run_ids"]) == 2
    assert proposed["historical_post_floors"] == {"workday:historical:fixture": 1}
    assert proposed["p90_post_seconds"] == copy["p90_post_seconds"]
    with pytest.raises(ValueError, match="fewer POSTs"):
        prepare([*receipts, copy], {}, **{**bounds, "probe_posts": 12})


def test_historical_workday_floor_affects_recovery_order_after_measured_cost_and_warm_tier():
    from src.scraper.company_careers.workday_admission import WorkdayAdmissionProfile
    from tests.test_workday_telemetry import AS_OF, workday_target

    names = ["warm", "unknown", "expensive", "historical", "measured"]
    keys = {name: source_health_key(workday_target(name)) for name in names}
    profile = WorkdayAdmissionProfile(
        1, {keys["measured"]: 1}, 2, lane_posts=25, probe_posts=10,
        historical_post_floors={keys["measured"]: 8, keys["expensive"]: 5, keys["historical"]: 1},
    )
    assert profile.post_estimate(keys["measured"]) == 1
    assert profile.post_estimate(keys["historical"]) == 2
    state = {keys["warm"]: {"last_successful_authoritative_inventory": AS_OF.isoformat()}}
    queue = workday_fixture.candidates(names, profile, state)
    assert queue[0].source_key == keys["warm"]
    assert queue[1].rotation_rank == min(board.rotation_rank for board in queue[1:])
    expected = [keys[name] for name in ("measured", "historical", "expensive", "unknown")]
    expected.remove(queue[1].source_key)
    assert [board.source_key for board in queue[2:]] == expected


@pytest.mark.parametrize("advertised,has_next,complete", [(1, False, True), (2, False, False), (1, True, False)])
def test_deel_counts_and_checks_entire_item_list_before_declaring_terminal(advertised, has_next, complete):
    from tests import test_ats_adapter_expansion_v2_batch_b as fixture

    target = fixture.deel_target()
    identifier = "21faddcf-7ad7-43f3-83b6-8a5615416aa2"
    url = f"{target.listing_url}/job-details/{identifier}/overview"

    def script(payload):
        return '<script type="application/ld+json">' + json.dumps(payload) + "</script>"

    body = "<html>" + script({
        "@type": "Organization", "name": "Example Carbon Technologies", "url": target.listing_url,
    }) + script({
        "@type": "ItemList", "numberOfItems": advertised, "hasNextPage": has_next,
        "itemListElement": [{"@type": "ListItem", "position": 1, "url": url}],
    }) + "</html>"
    detail_page = "<html>" + script({
        "@type": "JobPosting", "title": "Engineering Student", "datePosted": "2026-08-10",
        "hiringOrganization": {"name": "Example Carbon Technologies"},
        "jobLocation": [{"address": {"addressLocality": "Calgary", "addressCountry": "Canada"}}],
        "identifier": {"value": identifier}, "directApply": True, "url": url,
    }) + "</html>"
    session = fixture.Session([
        fixture.Response(body, url=target.listing_url), fixture.Response(detail_page, url=url),
    ])
    result, = CompanyCareersScanner(targets=[target], session=session).scan().results
    assert result.authoritative_for_absence == complete
    if complete:
        assert result.inventory_items_collected == 1
        assert result.terminal_evidence_type == "complete_collection_response"


def test_fanuc_reports_maintenance_without_following_provider_redirect():
    from tests import test_company_careers_adapter_expansion_v1_batch_c as fixture

    response = fixture.Response({}, status=302)
    response.headers["Location"] = "https://sorry.adp.com/new_dnp/"
    session = fixture.Session(gets=[response])
    result, = CompanyCareersScanner(targets=[fixture.myjobs_target()], session=session).scan().results

    assert result.error_type == "transient_upstream_http"
    assert "maintenance redirect" in result.error
    assert not result.authoritative_for_absence
    assert session.calls[0][2]["allow_redirects"] is False


@pytest.mark.parametrize("limit,complete", [(5, True), (4, False)])
def test_workday_nested_partitions_reserve_states_for_remaining_parent_siblings(limit, complete):
    from src.scraper.company_careers.adapters import workday
    from tests import test_phase4_workday_protocol as fixture

    class NestedSession(DatasetSession):
        def post(self, url, **kwargs):
            self.post_calls.append((url, kwargs))
            body = kwargs["json"]
            applied = body.get("appliedFacets") or {}
            chosen = dict((key, values[0]) for key, values in applied.items())
            offset = body.get("offset", 0)
            if not chosen:
                ids = range(2001)
                observed = {"region": {"A": 2000, "B": 1}}
            elif chosen == {"region": "A"}:
                ids = range(2000)
                observed = {
                    "region": {"A": 2000},
                    "threeWay": {"AA": 667, "AB": 667, "AC": 666},
                    "twoWay": {"L": 1000, "R": 1000},
                }
            elif chosen == {"region": "B"}:
                ids = range(2000, 2001)
                observed = {"region": {"B": 1}}
            else:
                choice = chosen["twoWay"]
                ids = range(1000) if choice == "L" else range(1000, 2000)
                observed = {"region": {"A": 1000}, "twoWay": {choice: 1000}}
            facets = [
                {"facetParameter": dimension, "values": [
                    {"id": value, "count": count} for value, count in counts.items()
                ]}
                for dimension, counts in observed.items()
            ]
            return fixture.Response({
                "total": len(ids), "facets": facets,
                "jobPostings": [fixture.item(index) for index in ids[offset:offset + workday.PAGE_SIZE]],
            })

    session = NestedSession(2001)
    result = workday.fetch_jobs(session, fixture.target(workday_max_partitions=limit))
    assert bool(result.scan["scan_complete"]) == complete
    assert result.scan["partition_count"] <= limit
    if complete:
        assert len(result.inventory_items) == result.scan["total_available"] == 2001
    else:
        assert result.scan["stop_reason"] == "workday_partition_count_limit"
        assert len(session.post_calls) == 2
