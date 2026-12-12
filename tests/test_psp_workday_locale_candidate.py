from dataclasses import replace
from pathlib import Path

import pytest

from src.integrations.supabase_job_store import source_key_for_external_id
from src.scraper.company_careers.registry import load_target_companies
from src.scraper.company_careers.scanner import CompanyCareersScanner
from src.scraper.company_careers.source_cooldown import source_health_key
from src.scraper.company_careers.workday_admission import has_authoritative_workday_binding
from tests.test_ats_completeness import Response, Session, postings


HOST = "investpsp.wd3.myworkdayjobs.com"
BOARD = f"https://{HOST}/en-US/psp_careers"
CXS = f"https://{HOST}/wday/cxs/investpsp/psp_careers/jobs"
CANDIDATE = (
    Path(__file__).resolve().parents[1]
    / "reports/canada-first-recovery/standalone/psp-workday-locale-candidate.yaml"
)


@pytest.fixture(scope="module")
def psp_targets():
    production = load_target_companies(apply_reliability_repairs=True)
    before, = [target for target in production if target.name == "PSP Investments"]
    fixture, = load_target_companies(str(CANDIDATE))
    return before, replace(before, workday_identity=fixture.workday_identity)


def test_explicit_psp_locale_keeps_cxs_and_inventory_identity(psp_targets):
    before, candidate = psp_targets
    assert not has_authoritative_workday_binding(before)
    assert has_authoritative_workday_binding(candidate)
    assert candidate.source_scope_key == before.source_scope_key == "psp investments::default"
    assert source_health_key(candidate) != source_health_key(before)
    payload = {"total": 1, "jobPostings": postings(0, 1)}
    session = Session(Response(payload))
    report = CompanyCareersScanner(
        targets=[candidate], session=session, parent_source_mappings=[],
    ).scan()
    result, = report.results
    assert not session.get_calls
    assert len(session.post_calls) == 1
    url, options = session.post_calls[0]
    assert url == CXS and options["json"]["offset"] == 0
    assert options["json"]["appliedFacets"] == {}
    assert result.total_available == result.inventory_items_collected == 1
    assert result.authoritative_for_absence
    job, = result.normalized_jobs
    assert job.url == f"{BOARD}/job/Remote/Role_R10000"
    assert report.protected_source_keys_by_company() == {
        candidate.name: (source_key_for_external_id(job.source, job.job_id),),
    }


@pytest.mark.parametrize("changes", [
    {"expected_workday_locale": ""},
    {"expected_workday_locale": "fr-CA"},
    {"expected_workday_locale": "fr-CA", "official_binding_target_url": f"https://{HOST}/fr-CA/psp_careers"},
    {"expected_workday_locale": "en-us"},
    {"expected_source_scope": "campus"},
    {"expected_workday_tenant": "other"},
    {"official_binding_target_url": f"https://{HOST}/psp_careers"},
    {"official_binding_target_url": f"https://{HOST}/en-US/other"},
    {"official_binding_target_url": f"https://{HOST}/en-US/psp_careers/jobs"},
    {"official_binding_target_url": f"https://other.example/en-US/psp_careers"},
    {"official_binding_target_url": f"https://{HOST}:444/en-US/psp_careers"},
    {"official_binding_target_url": f"https://user@{HOST}/en-US/psp_careers"},
    {"official_binding_target_url": BOARD + "?location=ca"},
    {"official_binding_target_url": BOARD + "#jobs"},
])
def test_psp_locale_requires_exact_reviewed_board(psp_targets, changes):
    _, candidate = psp_targets
    altered = replace(candidate, workday_identity={**candidate.workday_identity, **changes})
    assert not has_authoritative_workday_binding(altered)
    session = Session()
    result, = CompanyCareersScanner(
        targets=[altered], session=session, parent_source_mappings=[],
    ).scan().results
    assert not session.post_calls and not session.get_calls
    assert not result.authoritative_for_absence
