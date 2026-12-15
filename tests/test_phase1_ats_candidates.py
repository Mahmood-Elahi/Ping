from __future__ import annotations

from types import SimpleNamespace

import pytest

from scripts import validate_source_integrity_canaries as canaries
from src.scraper.company_careers.adapters import (
    greenhouse,
)
from src.scraper.company_careers.models import AdapterError
from src.scraper.company_careers.registry import load_target_companies
from src.scraper.company_careers.scanner import ADAPTERS


EXPECTED_CANDIDATES: dict[str, tuple[str, str | None]] = {}


ACTIVATED_PRODUCTION = {
    "ASML": ("smartrecruiters", "ASML1"),
    "SharkNinja": ("greenhouse", "sharkninjaoperatingllc"),
    "Box": ("greenhouse", "boxinc"),
    "Redis": ("ashby", "redis"),
    "Ripple": ("greenhouse", "ripple"),
    "Miro": ("greenhouse", "realtimeboardglobal"),
    "Intuitive Surgical": ("smartrecruiters", "intuitive"),
    "Wise": ("smartrecruiters", "wise"),
    "ServiceNow": ("smartrecruiters", "ServiceNow"),
}

CUSTOM_GREENHOUSE_PRODUCTION = {
    "Ripple": (
        "ripple.com",
        "https://ripple.com/careers/all-jobs/job/{id}?gh_jid={id}",
        "8225681",
        "https://ripple.com/careers/all-jobs/job/8225681?gh_jid=8225681",
    ),
    "Miro": (
        "miro.com",
        "https://miro.com/careers/vacancy/{id}?gh_jid={id}",
        "8805635002",
        "https://miro.com/careers/vacancy/8805635002?gh_jid=8805635002",
    ),
}


def test_activated_class_a_sources_use_exact_production_adapters() -> None:
    for apply_repairs in (False, True):
        targets = {
            target.name: target
            for target in load_target_companies(
                apply_reliability_repairs=apply_repairs,
            )
        }
        for name, expected in ACTIVATED_PRODUCTION.items():
            target = targets[name]
            assert (target.platform, target.slug) == expected
            assert ADAPTERS[target.platform]
        assert targets["ASML"].endpoint_url == (
            "https://api.smartrecruiters.com/v1/companies/ASML1/postings"
        )
        assert targets["SharkNinja"].allowed_apply_hosts == ["job-boards.greenhouse.io"]
        assert targets["Box"].allowed_apply_hosts == ["job-boards.greenhouse.io"]
        assert targets["Redis"].search_url == "https://jobs.ashbyhq.com/redis"
        assert targets["Wise"].endpoint_url == (
            "https://api.smartrecruiters.com/v1/companies/wise/postings"
        )
        assert targets["Wise"].allowed_apply_hosts == ["jobs.smartrecruiters.com"]
        assert targets["ServiceNow"].endpoint_url == (
            "https://api.smartrecruiters.com/v1/companies/ServiceNow/postings"
        )
        assert targets["ServiceNow"].allowed_apply_hosts == [
            "jobs.smartrecruiters.com"
        ]


def test_custom_greenhouse_production_requires_exact_path_and_query_ids() -> None:
    targets = {target.name: target for target in load_target_companies()}
    for name, (_host, _template, job_id, url) in CUSTOM_GREENHOUSE_PRODUCTION.items():
        target = targets[name]
        contract = greenhouse._apply_url_contract(target)
        item = {
            "id": job_id,
            "title": f"{name} role",
            "location": {"name": "Remote"},
            "absolute_url": url,
        }
        assert greenhouse._listing_record(item, target, {}, contract).url == url
        bad_item = {**item, "absolute_url": url.replace(f"/{job_id}?", "/999?")}
        with pytest.raises(AdapterError, match="exact board and stable ID"):
            greenhouse._listing_record(bad_item, target, {}, contract)


def test_reviewed_high_volume_smartrecruiters_budgets_are_exact_and_scoped() -> None:
    assert canaries.smartrecruiters_canary_request_budget(403) == 5
    assert canaries.smartrecruiters_canary_request_budget(708) == 8
    wise = SimpleNamespace(name="Wise", platform="smartrecruiters")
    service_now = SimpleNamespace(name="ServiceNow", platform="smartrecruiters")
    canaries.validate_request_budget(5, [wise])
    canaries.validate_request_budget(8, [service_now])
    with pytest.raises(ValueError, match="between 1 and 52"):
        canaries.validate_request_budget(53, [service_now])
