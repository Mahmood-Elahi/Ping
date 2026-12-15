"""Exercise production preprocessing and scanner orchestration using synthetic HTTP."""
from dataclasses import asdict, replace
from datetime import datetime, timezone
from functools import lru_cache

import pytest
import requests


from scripts.validate_source_integrity_canaries import CanaryBudgetReached
from src.scraper.company_careers.adapters import sap_successfactors as sf

from src.scraper.company_careers.adapters import successfactors_recovery_routing as routing
from src.scraper.company_careers.adapters import successfactors_table_recovery
from src.scraper.company_careers.freshness import FreshnessRuntime, load_freshness_config
from src.scraper.company_careers.models import AdapterError, CompanyTarget
from src.scraper.company_careers.registry import load_target_companies
from src.scraper.company_careers.scanner import CompanyCareersScanner
from src.scraper.company_careers.source_cooldown import source_health_key
from src.scraper.company_careers.student_roles import configure_student_targets
from tests.successfactors_activation_fixtures import REVIEWED, SnapshotSession
from tests.test_sap_successfactors import FakeResponse, FakeSession, table_html, table_job, tile_html, tile_job



@lru_cache(maxsize=1)
def registry():
    return {t.name: t for t in load_target_companies(apply_reliability_repairs=True)}


@pytest.fixture(autouse=True)
def synthetic_transport_only(monkeypatch):
    def forbidden(*args, **kwargs):
        raise AssertionError("A production-configuration test attempted external HTTP")
    monkeypatch.setattr(requests.sessions.Session, "request", forbidden)
    monkeypatch.setattr(requests.sessions.Session, "send", forbidden)
    monkeypatch.setattr(sf.time, "sleep", lambda *_: None)


@pytest.mark.parametrize("name", REVIEWED)
@pytest.mark.parametrize("include_new_grad", [False, True])
def test_actual_dashboard_preprocessing_preserves_certified_source(name, include_new_grad):
    original = registry()[name]
    target = configure_student_targets([original], include_new_grad=include_new_grad)[0]
    assert asdict(target) == asdict(original)
    if name == "Spartan Controls":
        assert successfactors_table_recovery.is_reviewed(target)
    else:
        assert routing.mode(target) == "reviewed"
    assert source_health_key(target) == source_health_key(original)
    assert asdict(configure_student_targets([target])[0]) == asdict(target)


@pytest.mark.parametrize("variant", [None, "rmk_table", "rmk_tile", "rmk_columnized", "unknown"])
@pytest.mark.parametrize("initial", [False, True])
def test_only_columnized_sources_gain_selective_detail_enrichment(variant, initial):
    target = CompanyTarget(name="Fixture", platform="sap_successfactors",
                           endpoint_variant=variant, selective_detail_enrichment=initial)
    configured = configure_student_targets([target])[0]
    assert configured.selective_detail_enrichment is (True if variant == "rmk_columnized" else initial)
    assert target.selective_detail_enrichment is initial
    expected = asdict(target)
    expected["selective_detail_enrichment"] = configured.selective_detail_enrichment
    assert asdict(configured) == expected


@pytest.mark.parametrize("name", REVIEWED)
@pytest.mark.parametrize("scenario", ["success", "zero", "pagination", "mutation_once",
    "missing_total", "zero_missing_total", "premature_short", "duplicates", "conflicting_id",
    "repeated_page", "malformed", "foreign_apply", "bad_next", "identity", "timeout", "second_mutation"])
def test_production_scanner_retains_inventory_and_absence_gates(name, scenario):
    target = configure_student_targets([registry()[name]])[0]
    session = SnapshotSession(name, scenario)
    report = CompanyCareersScanner(targets=[target], session=session, parent_source_mappings=[]).scan()
    result = report.results[0]
    complete = scenario in {"success", "zero", "pagination", "mutation_once"}
    assert result.scan_complete is complete
    assert result.inventory_complete is complete
    assert result.authoritative_for_absence is complete
    assert bool(report.authoritative_source_scopes()) is complete
    assert not complete or result.fetched_count == {"success": 3, "zero": 0, "pagination": 26, "mutation_once": 26}[scenario]
    assert session.requests_started > 0
    if scenario == "bad_next":
        assert session.requests_started == 1


@pytest.mark.parametrize("name", REVIEWED)
def test_production_physical_transport_cap_cannot_authorize_absence(name):
    class OneRequestSession(SnapshotSession):
        def get(self, url, **kwargs):
            if self.requests_started >= 1:
                raise CanaryBudgetReached("Synthetic physical transport cap")
            return super().get(url, **kwargs)
    target = configure_student_targets([registry()[name]])[0]
    session = OneRequestSession(name, "pagination")
    report = CompanyCareersScanner(targets=[target], session=session, parent_source_mappings=[]).scan()
    result = report.results[0]
    assert session.requests_started == 1
    assert not result.scan_complete and not result.authoritative_for_absence
    assert report.authoritative_source_scopes() == ()


@pytest.mark.parametrize("name", REVIEWED)
@pytest.mark.parametrize("field,value", [("identity_regex", ".*"), ("source_scope", "other"),
    ("allowed_apply_hosts", ["unapproved.example"]), ("search_url", "https://unapproved.example/search/"),
    ("selective_detail_enrichment", True)])
def test_preprocessing_does_not_repair_or_hide_a_tampered_contract(name, field, value):
    target = configure_student_targets([replace(registry()[name], **{field: value})])[0]
    session = SnapshotSession(name)
    if name == "Spartan Controls" and field == "selective_detail_enrichment":
        # The later live certificate explicitly opts this exact target into the table parser.
        assert asdict(target) == asdict(registry()[name])
        assert successfactors_table_recovery.is_reviewed(target)
        target = replace(target, endpoint_variant="rmk_tile")
    with pytest.raises(AdapterError, match="profile identity"):
        sf.fetch_jobs(session, target)
    assert session.requests_started == 0
    report = CompanyCareersScanner(targets=[target], session=session, parent_source_mappings=[]).scan()
    assert report.results[0].source_health_code == "identity_failure"
    assert not report.results[0].authoritative_for_absence
    assert not report.results[0].scan_complete
    assert report.authoritative_source_scopes() == ()


@pytest.mark.parametrize("name", ('Festo', 'Volkswagen Group', 'TELUS', 'Hatch', 'VIA Rail'))
@pytest.mark.parametrize("scenario", ["success", "zero", "missing_total", "malformed", "foreign_apply", "timeout"])
def test_existing_sources_preserve_old_production_behavior_without_the_unused_flag(name, scenario):
    original = registry()[name]
    old_production = replace(original, selective_detail_enrichment=True)
    fixed_production = configure_student_targets([original])[0]
    assert fixed_production.endpoint_variant == "rmk_table"
    assert not fixed_production.selective_detail_enrichment
    assert routing.mode(fixed_production) == "baseline"

    def run(target):
        session = SnapshotSession(name, scenario)
        if scenario in {"success", "zero"}:
            result = sf.fetch_jobs(session, target)
            assert len(result.jobs) == (3 if scenario == "success" else 0)
            return result.jobs, dict(result.scan), session.calls
        error = requests.Timeout if scenario == "timeout" else AdapterError
        with pytest.raises(error) as failure:
            sf.fetch_jobs(session, target)
        return str(failure.value), session.calls

    assert run(fixed_production) == run(old_production)


def test_production_routes_respect_table_precedence():
    configured = configure_student_targets(list(registry().values()))
    # The current dispatcher checks the later, separately sealed Lam table profile first.
    configured = [t for t in configured if t.platform == "sap_successfactors"]
    table_names = {t.name for t in configured if successfactors_table_recovery.is_reviewed(t)}
    assert table_names == {"Lam Research", "ZF Friedrichshafen", "Celestica", "ExxonMobil",
                           "FortisBC", "Halliburton", "NOVA Chemicals", "PCL Construction",
                           "Spartan Controls", "Teradyne", "Aecon", "John Deere", "Volvo Cars"}
    modes = {t.name: routing.mode(t) for t in configured if t.name not in table_names}
    assert sum(mode == "reviewed" for mode in modes.values()) == 9
    assert all(mode == ("reviewed" if name in REVIEWED else "baseline") for name, mode in modes.items())


@pytest.mark.parametrize("name", ["Festo", "Volkswagen Group", "TELUS", "Hatch", "VIA Rail",
                                  "KUKA", "Ferrari", "Pembina Pipeline", "Precision Drilling",
                                  "Descartes Systems Group", "ATS Corporation"])
def test_unproven_employer_cannot_advance_removal(name):
    target = registry()[name]
    assert not target.identity_regex
    render, job = (tile_html, tile_job) if target.endpoint_variant == sf.TILE_VARIANT else (table_html, table_job)
    runtime = FreshnessRuntime(config=load_freshness_config(), previous_state=None,
                               as_of=datetime(2026, 8, 10, tzinfo=timezone.utc))
    for jobs in ([job()], [], []):
        session = FakeSession([FakeResponse(render(jobs))])
        report = CompanyCareersScanner(targets=[target], session=session, parent_source_mappings=[]).scan()
        result = report.results[0]
        assert result.fetched_count == len(jobs)
        assert result.source_identity_status == "unproven"
        assert not result.scan_complete and not result.authoritative_for_absence
        assert report.authoritative_source_scopes() == ()
        entry, = runtime.process_report(report).state["jobs"].values()
        assert entry["missing_scan_count"] == 0
        assert entry["lifecycle_status"] == "active"


@pytest.mark.parametrize("name", ["SAP", "Enerflex"])
@pytest.mark.parametrize("fault", ["foreign_next", "filtered_next", "foreign_response", "redirect"])
def test_successfactors_rejects_changed_destination_before_continuing(name, fault):
    target = registry()[name]
    if target.endpoint_variant == sf.TILE_VARIANT:
        html = tile_html([tile_job()], total=2, page_size=1)
    else:
        html = table_html([table_job()], total=2, next_offset=1)
    html = html.replace("Example Jobs", name + " Jobs")
    if fault == "foreign_next":
        html = html.replace("?q=", "https://unapproved.example/search/?q=")
    if fault == "filtered_next":
        html = html.replace("?q=", "?q=restricted")

    class Session(FakeSession):
        def get(self, url, **kwargs):
            response = super().get(url, **kwargs)
            if fault == "foreign_response":
                response.url = "https://unapproved.example/search/"
            if fault == "redirect":
                response.status_code = 302
            return response

    session = Session([FakeResponse(html)])
    report = CompanyCareersScanner(targets=[target], session=session, parent_source_mappings=[]).scan()
    assert len(session.calls) == 1
    assert session.calls[0][1]["allow_redirects"] is False
    assert report.results[0].source_identity_status == "failed"
    assert report.authoritative_source_scopes() == ()


@pytest.mark.parametrize("name", ["SAP", "Keyence", "Lam Research"])
def test_table_rechecks_employer_on_next_page(name):
    target = registry()[name]
    title = "Lam Research Corporation" if name == "Lam Research" else name
    first = table_html([table_job(1)], total=2, next_offset=1).replace("Example Jobs", title.upper() + " Jobs")
    second = table_html([table_job(2)], total=2, offset=1)
    session = FakeSession([FakeResponse(first), FakeResponse(second)])
    report = CompanyCareersScanner(targets=[target], session=session, parent_source_mappings=[]).scan()
    assert len(session.calls) == 2
    assert report.results[0].source_identity_status == "failed"
    assert report.authoritative_source_scopes() == ()
