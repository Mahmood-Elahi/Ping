from __future__ import annotations

from copy import deepcopy
from pathlib import Path

import pytest

from src.scraper.company_careers.adapters import workday
from src.scraper.company_careers.models import CompanyTarget
from src.scraper.company_careers.registry import load_target_companies


ROOT = Path(__file__).resolve().parents[1]
PRODUCTION = ROOT / "config" / "target_companies.yaml"


def identity() -> dict[str, str]:
    return {
        "evidence_source": "tests/fixtures/example_official_binding.html",
        "official_source_url": "https://careers.example.com/jobs",
        "official_binding_type": "direct_link",
        "official_binding_target_url": (
            "https://example.wd1.myworkdayjobs.com/External"
        ),
        "expected_employer_name": "Example",
        "expected_source_scope": "default",
        "expected_workday_tenant": "example",
        "expected_workday_site": "External",
        "expected_workday_hostname": "example.wd1.myworkdayjobs.com",
        "expected_apply_hostname": "example.wd1.myworkdayjobs.com",
    }


def target(**overrides) -> CompanyTarget:
    values = {
        "name": "Example",
        "platform": "workday",
        "tenant": "example",
        "wd_subdomain": "wd1",
        "site_id": "External",
        "source_scope": "default",
        "allowed_apply_hosts": ["example.wd1.myworkdayjobs.com"],
        "workday_identity": identity(),
    }
    values.update(overrides)
    return CompanyTarget(**values)


def test_exact_reviewed_workday_identity_contract_validates() -> None:
    status, diagnostic = workday._configured_identity_evidence(
        target(), "External", "example.wd1.myworkdayjobs.com"
    )
    assert status == "validated"
    assert diagnostic["expected_employer_name"] == "Example"
    assert diagnostic["expected_source_scope"] == "default"
    assert diagnostic["expected_apply_hostname"] == (
        "example.wd1.myworkdayjobs.com"
    )


@pytest.mark.parametrize(
    ("field", "wrong_value"),
    [
        ("expected_workday_tenant", "other"),
        ("expected_workday_site", "Wrong"),
        ("expected_workday_hostname", "other.wd1.myworkdayjobs.com"),
        ("expected_employer_name", "Similar Example Holdings"),
        ("expected_source_scope", "subsidiary"),
        ("expected_apply_hostname", "apply.example.test"),
        ("official_binding_target_url", "https://other.wd1.myworkdayjobs.com/External"),
        ("official_binding_type", "name_similarity"),
    ],
)
def test_workday_identity_mismatches_fail_closed(field: str, wrong_value: str) -> None:
    evidence = deepcopy(identity())
    evidence[field] = wrong_value
    status, diagnostic = workday._configured_identity_evidence(
        target(workday_identity=evidence),
        "External",
        "example.wd1.myworkdayjobs.com",
    )
    assert status == "failed"
    assert diagnostic["exact_binding"] is False


def test_workday_identity_rejects_ats_as_official_careers_source() -> None:
    evidence = deepcopy(identity())
    evidence["official_source_url"] = (
        "https://example.wd1.myworkdayjobs.com/External"
    )
    status, diagnostic = workday._configured_identity_evidence(
        target(workday_identity=evidence),
        "External",
        "example.wd1.myworkdayjobs.com",
    )
    assert status == "failed"
    assert diagnostic["official_source_is_first_party_https"] is False


def test_workday_identity_requires_every_proof_field() -> None:
    for field in identity():
        evidence = deepcopy(identity())
        evidence.pop(field)
        status, diagnostic = workday._configured_identity_evidence(
            target(workday_identity=evidence),
            "External",
            "example.wd1.myworkdayjobs.com",
        )
        assert status == "failed", field
        assert field in diagnostic["missing_fields"]


def test_cameco_static_source_has_no_terminal_contract() -> None:
    configured = {target.name: target for target in load_target_companies(str(PRODUCTION))}
    cameco = configured["Cameco"]
    assert cameco.platform == "static_html"
    assert cameco.pagination_url_template is None
    assert cameco.next_page_selector is None
    assert cameco.empty_selector is None
    assert cameco.single_page_collection is False
