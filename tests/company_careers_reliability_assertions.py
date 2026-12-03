from __future__ import annotations

from copy import deepcopy
from pathlib import Path
from typing import Any, Mapping, Sequence

import yaml

from src.scraper.company_careers.models import (
    ADAPTER_SAFETY_BUDGET_DEFAULTS,
    CompanyTarget,
)


ROOT = Path(__file__).resolve().parents[1]
REPAIRS = ROOT / "config" / "company_careers_reliability_repairs_v1.yaml"
WORKDAY_BATCH1_ACTIVATION = (
    ROOT / "config" / "target_companies.workday_identity_batch1_activation_proposal.yaml"
)
WORKDAY_BATCH2_ACTIVATION = (
    ROOT / "config" / "target_companies.workday_identity_batch2_activation_proposal.yaml"
)

# Historical rollout registries intentionally preserve their original bytes.
# Approved in-place Phase 1 source migrations intentionally differ from the
# immutable historical rollout registries. Prefix assertions compare only these
# named companies to their reviewed production contracts while continuing to
# compare every other entry byte-for-byte after reliability repairs.
APPROVED_SOURCE_MIGRATIONS: dict[str, dict[str, Any]] = {
    "servicenow": {
        "name": "ServiceNow",
        "platform": "smartrecruiters",
        "slug": "ServiceNow",
        "endpoint_variant": "companies_postings_v1",
        "careers_url": "https://careers.servicenow.com/",
        "endpoint_url": (
            "https://api.smartrecruiters.com/v1/companies/ServiceNow/postings"
        ),
        "identity_regex": "^ServiceNow$",
        "allowed_apply_hosts": ["jobs.smartrecruiters.com"],
        "page_size": 100,
        "max_pages": 8,
        "max_jobs": 800,
        "max_response_bytes": 3_000_000,
        "selective_detail_enrichment": False,
    },
    "sgs": {
        "name": "SGS",
        "platform": "smartrecruiters",
        "careers_url": "https://www.sgs.com/en/careers-at-sgs",
        "slug": "SGS",
        "endpoint_url": "https://api.smartrecruiters.com/v1/companies/SGS/postings",
        "endpoint_variant": "companies_postings_v1",
        "identity_regex": "^SGS$",
        "allowed_apply_hosts": ["jobs.smartrecruiters.com"],
        "page_size": 100,
        "max_pages": 50,
        "max_jobs": 5_000,
        "max_response_bytes": 3_000_000,
        "selective_detail_enrichment": False,
    },
    "bosch": {
        "name": "Bosch",
        "platform": "smartrecruiters",
        "slug": "BoschGroup",
        "endpoint_variant": "companies_postings_v1",
        "careers_url": "https://jobs.bosch.com/en/",
        "endpoint_url": "https://api.smartrecruiters.com/v1/companies/BoschGroup/postings",
        "identity_regex": "^Bosch Group$",
        "allowed_apply_hosts": ["jobs.smartrecruiters.com"],
        "page_size": 100,
        "max_pages": 50,
        "max_jobs": 5_000,
        "max_response_bytes": 3_000_000,
        "selective_detail_enrichment": False,
    },
    "waymo": {
        "name": "Waymo",
        "platform": "greenhouse",
        "slug": "waymo",
        "endpoint_variant": "boards_api_v1_strict",
        "careers_url": "https://careers.withwaymo.com/jobs/search",
        "search_url": "https://job-boards.greenhouse.io/waymo",
        "original_workbook_rank": 12,
        "allowed_apply_hosts": ["careers.withwaymo.com"],
        "apply_url_template": "https://careers.withwaymo.com/jobs?gh_jid={id}",
        "max_pages": 1,
        "max_jobs": 10_000,
        "max_response_bytes": 3_000_000,
        "evidence_source": (
            "jobseek apps/crawler/data/boards.csv waymo-greenhouse entry "
            "(local reference only)"
        ),
        "evidence_confidence": "low",
    },
    "ripple": {
        "name": "Ripple",
        "platform": "greenhouse",
        "slug": "ripple",
        "endpoint_variant": "boards_api_v1_strict",
        "careers_url": "https://ripple.com/careers/",
        "search_url": "https://boards.greenhouse.io/ripple",
        "original_workbook_rank": 70,
        "allowed_apply_hosts": ["ripple.com"],
        "apply_url_template": (
            "https://ripple.com/careers/all-jobs/job/{id}?gh_jid={id}"
        ),
        "max_pages": 1,
        "max_jobs": 10_000,
        "max_response_bytes": 3_000_000,
    },
    "wise": {
        "name": "Wise",
        "platform": "smartrecruiters",
        "slug": "wise",
        "endpoint_variant": "companies_postings_v1",
        "careers_url": "https://wise.jobs/jobs",
        "endpoint_url": "https://api.smartrecruiters.com/v1/companies/wise/postings",
        "identity_regex": "^Wise$",
        "original_workbook_rank": 65,
        "allowed_apply_hosts": ["jobs.smartrecruiters.com"],
        "page_size": 100,
        "max_pages": 10,
        "max_jobs": 1_000,
        "max_response_bytes": 3_000_000,
    },
    "asml": {
        "name": "ASML",
        "platform": "smartrecruiters",
        "slug": "ASML1",
        "endpoint_variant": "companies_postings_v1",
        "careers_url": "https://www.asml.com/en/careers/find-your-job",
        "endpoint_url": "https://api.smartrecruiters.com/v1/companies/ASML1/postings",
        "identity_regex": "^ASML$",
        "allowed_apply_hosts": ["jobs.smartrecruiters.com"],
        "original_workbook_rank": 26,
        "page_size": 100,
        "max_pages": 10,
        "max_jobs": 1_000,
        "max_response_bytes": 3_000_000,
    },
    "sharkninja": {
        "name": "SharkNinja",
        "platform": "greenhouse",
        "slug": "sharkninjaoperatingllc",
        "endpoint_variant": "boards_api_v1_strict",
        "careers_url": "https://careers.sharkninja.com/",
        "search_url": "https://job-boards.greenhouse.io/sharkninjaoperatingllc",
        "allowed_apply_hosts": ["job-boards.greenhouse.io"],
        "original_workbook_rank": None,
        "max_pages": 1,
        "max_jobs": 10_000,
        "max_response_bytes": 3_000_000,
    },
    "box": {
        "name": "Box",
        "platform": "greenhouse",
        "slug": "boxinc",
        "endpoint_variant": "boards_api_v1_strict",
        "careers_url": "https://careers.box.com/en/",
        "search_url": "https://job-boards.greenhouse.io/boxinc",
        "original_workbook_rank": None,
        "max_pages": 1,
        "max_jobs": 10_000,
        "max_response_bytes": 3_000_000,
        "allowed_apply_hosts": ["job-boards.greenhouse.io"],
    },
    "miro": {
        "name": "Miro",
        "platform": "greenhouse",
        "slug": "realtimeboardglobal",
        "endpoint_variant": "boards_api_v1_strict",
        "careers_url": "https://miro.com/careers/",
        "search_url": "https://job-boards.greenhouse.io/realtimeboardglobal",
        "original_workbook_rank": None,
        "allowed_apply_hosts": ["miro.com"],
        "apply_url_template": "https://miro.com/careers/vacancy/{id}?gh_jid={id}",
        "max_pages": 1,
        "max_jobs": 10_000,
        "max_response_bytes": 3_000_000,
    },
    "redis": {
        "name": "Redis",
        "platform": "ashby",
        "slug": "redis",
        "careers_url": "https://redis.io/company/careers/current-job-openings/",
        "search_url": "https://jobs.ashbyhq.com/redis",
        "original_workbook_rank": None,
        "max_pages": 1,
        "max_jobs": 10_000,
        "max_response_bytes": 3_000_000,
        "allowed_apply_hosts": ["jobs.ashbyhq.com"],
    },
}

_workday_batch1 = yaml.safe_load(
    WORKDAY_BATCH1_ACTIVATION.read_text(encoding="utf-8")
) or {}
for _row in _workday_batch1.get("target_companies") or []:
    APPROVED_SOURCE_MIGRATIONS[str(_row["name"]).casefold()] = _row

_workday_batch2 = yaml.safe_load(
    WORKDAY_BATCH2_ACTIVATION.read_text(encoding="utf-8")
) or {}
for _row in _workday_batch2.get("target_companies") or []:
    APPROVED_SOURCE_MIGRATIONS[str(_row["name"]).casefold()] = _row

# This approved recovery supersedes historical prefix assumptions for exactly
# nineteen raw rows. Validate the complete, hash-bound activation before using
# its explicit before/after comparison; never derive exceptions from production.
from scripts import validate_workday_recovery_activation as workday_recovery
import json

workday_recovery.validate_package()
_recovery_changes = json.loads(
    (ROOT / workday_recovery.PACKAGE / "comparison.json").read_text(encoding="utf-8")
)["raw_rows_changed"]
for _change in _recovery_changes:
    APPROVED_SOURCE_MIGRATIONS[_change["company"].casefold()] = _change["after"]


# Later SuccessFactors recovery is validated independently, then added only to
# the historical assertion map. Production never reads this test helper.
from scripts import validate_successfactors_ten_activation as successfactors_recovery

successfactors_recovery.validate()
_successfactors_changes = json.loads(
    (ROOT / successfactors_recovery.PACKAGE / 'raw_comparison.json').read_text()
)
for _change in _successfactors_changes:
    if _change['before'] != _change['after']:
        APPROVED_SOURCE_MIGRATIONS[_change['company'].casefold()] = _change['after']


# Compose the eleven later activations from their independently sealed certificates.
# Compare raw rows exactly, including whether a default-valued field was present.
from scripts import validate_recovery_eight_activation as eight
from scripts import validate_recovery_three_activation as three

eight.validate()
three.validate()
_three_proof = three.evidence()
_after_eight = yaml.safe_load(_three_proof["predecessor_registry_utf8"])["target_companies"]
for _row in _after_eight:
    if _row["name"] in eight.NAMES:
        APPROVED_SOURCE_MIGRATIONS[_row["name"].casefold()] = _row
_three_fields = {
    "Adobe": ("workday_identity", "search_url", "careers_url", "allowed_apply_hosts"),
    "Workday": ("workday_identity", "search_url", "careers_url"),
    "Lam Research": ("identity_regex", "allowed_apply_hosts", "selective_detail_enrichment"),
}
for _cert in _three_proof["certificates"]:
    _source = _cert["source"]
    _name = _source["company"]
    _row = deepcopy(_three_proof["rollback"][_name]["raw_row"])
    _row.update({k: _source["exact_preprocessed_target"][k] for k in _three_fields[_name]})
    APPROVED_SOURCE_MIGRATIONS[_name.casefold()] = _row


from scripts import validate_smartrecruiters_recovery as smartrecruiters_recovery

smartrecruiters_recovery.validate()
for _cert in smartrecruiters_recovery.certificate()["certificates"]:
    APPROVED_SOURCE_MIGRATIONS[_cert["company"].casefold()] = _cert["proposed"]["target_companies.yaml"]


from scripts import validate_followup_recovery as followup_recovery

followup_recovery.validate()
for _cert in followup_recovery.certificate()["certificates"]:
    APPROVED_SOURCE_MIGRATIONS[_cert["company"].casefold()] = yaml.safe_load(_cert["raw_after"])[0]


from scripts import validate_closeout_recovery as closeout_recovery

closeout_recovery.validate()
for _cert in closeout_recovery.certificate()["sources"]:
    if "rows" in _cert:
        APPROVED_SOURCE_MIGRATIONS[_cert["company"].casefold()] = yaml.safe_load(
            _cert["rows"][closeout_recovery.REGISTRY]["after"]
        )[0]


from scripts import validate_certified_recovery_activation as certified_activation

certified_activation.validate()
for _name, _case in certified_activation.proof()["sources"].items():
    if _case["registry_edit"]:
        APPROVED_SOURCE_MIGRATIONS[_name.casefold()] = yaml.safe_load(_case["after"])[0]

for _name, _case in certified_activation.portfolio_rollback()[certified_activation.REGISTRY]["rows"].items():
    APPROVED_SOURCE_MIGRATIONS[_name.casefold()] = yaml.safe_load(_case["after"])[0]


APPROVED_DISCOVERY_ONLY_PROMOTIONS = {
    "athabasca oil",
    "bombardier",
    "cn rail",
    "cpkc",
    "eaton",
    "ecobee",
    "emerson",
    "espressif systems",
    "fortinet",
    "globalfoundries",
    "goldman sachs",
    "honeywell",
    "hp inc.",
    "kinross gold",
    "meta",
    "micron",
    "microsoft",
    "nordic semiconductor",
    "nutrien",
    "oracle",
    "qualcomm",
    "rivian",
    "scotiabank",
    "seagate",
    "stantec",
    "zalando",
}


def with_reliability_repairs(
    entries: Sequence[Mapping[str, Any]],
) -> list[dict[str, Any]]:
    """Apply validated repairs and explicitly approved in-place migrations."""
    data = yaml.safe_load(REPAIRS.read_text(encoding="utf-8")) or {}
    repairs = data.get("company_careers_reliability_repairs") or []
    by_name = {str(item["name"]).casefold(): item for item in repairs}
    result = []
    for item in entries:
        key = str(item.get("name") or "").casefold()
        migrated = APPROVED_SOURCE_MIGRATIONS.get(key)
        expected = deepcopy(migrated or by_name.get(key, item))
        if key in APPROVED_DISCOVERY_ONLY_PROMOTIONS:
            expected["inventory_authority"] = "discovery_only"
        result.append(expected)
    return result


def assert_historical_prefix(
    testcase: Any,
    production: Sequence[Mapping[str, Any]],
    historical: Sequence[Mapping[str, Any]],
) -> None:
    testcase.assertGreaterEqual(len(production), len(historical))
    testcase.assertEqual(
        list(production[: len(historical)]),
        with_reliability_repairs(historical),
    )


def assert_historical_registry_bytes(
    testcase: Any,
    production_bytes: bytes,
    historical_bytes: bytes,
) -> None:
    production = (yaml.safe_load(production_bytes) or {})["target_companies"]
    historical = (yaml.safe_load(historical_bytes) or {})["target_companies"]
    assert_historical_prefix(testcase, production, historical)


def assert_historical_target_prefix(
    testcase: Any,
    production: Sequence[CompanyTarget],
    historical: Sequence[CompanyTarget],
) -> None:
    repaired_items = with_reliability_repairs(
        [vars(target) for target in historical]
    )
    for item in repaired_items:
        defaults = ADAPTER_SAFETY_BUDGET_DEFAULTS.get(str(item.get("platform")))
        if defaults and item.get("name") != "ATCO" and not item.get("preserve_explicit_bounds"):
            item.update(defaults)
    repaired = [CompanyTarget.from_dict(item) for item in repaired_items]
    testcase.assertGreaterEqual(len(production), len(historical))
    testcase.assertEqual(list(production[: len(historical)]), repaired)
