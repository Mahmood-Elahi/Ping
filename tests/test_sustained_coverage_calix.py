from pathlib import Path

import yaml

from src.scraper.company_careers.registry import load_target_companies
from src.scraper.company_careers.scanner import CompanyCareersScanner
from tests.test_phase4_workday_protocol import DatasetSession


PACKAGE = Path(__file__).resolve().parents[1] / "reports/sustained-coverage-recovery"


def test_calix_candidate_uses_the_retained_exact_site_and_keeps_production_rollback():
    candidate, = load_target_companies(str(PACKAGE / "calix-candidate.yaml"))
    session = DatasetSession(11)
    scanner = CompanyCareersScanner(targets=[candidate], session=session)
    result, = scanner.scan().results

    assert result.authoritative_for_absence
    assert result.inventory_items_collected == result.total_available == 11
    assert [url for url, _ in session.post_calls] == [
        "https://calix.wd1.myworkdayjobs.com/wday/cxs/calix/External/jobs",
    ]
    assert candidate.workday_request_budget == 4

    rows = yaml.safe_load((PACKAGE.parents[1] / "config/target_companies.yaml").read_text())["target_companies"]
    production, = [row for row in rows if row["name"] == "Calix"]
    rollback, = yaml.safe_load((PACKAGE / "calix-rollback.yaml").read_text())["target_companies"]
    assert production == rollback
    assert "workday_identity" not in production
    assert candidate.source_scope_key == "calix::default"
