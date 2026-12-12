from dataclasses import replace

import pytest

from src.scraper.company_careers.models import InventoryAuthority
from src.scraper.company_careers.registry import load_target_companies
from src.scraper.company_careers.scanner import CompanyCareersScanner
from src.scraper.company_careers.source_cooldown import source_health_key
from tests.test_sap_successfactors import FakeResponse, FakeSession as SuccessFactorsSession, table_html, table_job


@pytest.fixture
def targets():
    return {item.name: item for item in load_target_companies(apply_reliability_repairs=True)}


def test_scotiabank_reviewed_title_recovers_positive_inventory_only(targets):
    browser_title = "<title>Scotiabank Jobs</title>"
    source = targets["Scotiabank"]
    prior = replace(source, identity_regex=None)
    assert source.inventory_authority == InventoryAuthority.DISCOVERY_ONLY
    assert source_health_key(source) != source_health_key(prior)
    assert source.source_scope_key == prior.source_scope_key

    def scan(configured, title, *, zero=False):
        listing = table_html([] if zero else [table_job()]).replace("<title>Example Jobs</title>", title)
        session = SuccessFactorsSession([FakeResponse(listing)])
        report = CompanyCareersScanner(
            targets=[configured], session=session, parent_source_mappings=[],
        ).scan()
        assert len(session.calls) == 1
        assert session.calls[0][0] == source.search_url
        assert report.authoritative_source_scopes() == ()
        return report.results[0]

    missing_marker = scan(prior, browser_title)
    branded = scan(source, browser_title)
    mismatched = scan(source, "<title>Other Bank Jobs</title><!-- Scotiabank -->")
    branded_zero = scan(source, browser_title, zero=True)
    assert missing_marker.error_type == "identity_failure"
    assert branded.fetched_count == 1 and branded.positive_inventory_usable
    assert mismatched.error_type == "validation_identity_mismatch"
    assert mismatched.fetched_count == 0
    assert branded_zero.fetched_count == 0
    assert not branded_zero.authoritative_for_absence
