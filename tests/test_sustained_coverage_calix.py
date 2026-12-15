from pathlib import Path

import yaml

from src.scraper.company_careers.registry import load_target_companies
from src.scraper.company_careers.scanner import CompanyCareersScanner
from tests.test_phase4_workday_protocol import DatasetSession


FIXTURES = Path(__file__).parent / "fixtures"


def test_calix_candidate_uses_the_retained_exact_site_without_activating_production():
    candidate, = load_target_companies(str(FIXTURES / "calix-candidate.yaml"))
    session = DatasetSession(11)
    scanner = CompanyCareersScanner(targets=[candidate], session=session)
    result, = scanner.scan().results

    assert result.authoritative_for_absence
    assert result.inventory_items_collected == result.total_available == 11
    assert [url for url, _ in session.post_calls] == [
        "https://calix.wd1.myworkdayjobs.com/wday/cxs/calix/External/jobs",
    ]
    assert candidate.workday_request_budget == 4

    rows = yaml.safe_load((FIXTURES.parents[1] / "config/target_companies.yaml").read_text())["target_companies"]
    production, = [row for row in rows if row["name"] == "Calix"]
    assert "workday_identity" not in production
    assert candidate.source_scope_key == "calix::default"
