"""Exercise the retained static HTML charset cases and Imperial Oil quarantine."""
import json
from datetime import datetime, timedelta, timezone
from unittest.mock import Mock

import pytest

from src.scraper.company_careers.freshness import (
    empty_freshness_state,
    load_freshness_config,
    reconcile_lifecycle,
)
from src.scraper.company_careers.models import CoverageStatus
from src.scraper.company_careers.registry import load_target_companies
from src.scraper.company_careers.scanner import CompanyCareersScanner
from src.scraper.company_careers.student_roles import configure_student_targets
from tests.test_remaining_twenty_recovery import company_page
from tests.test_static_html_adapter import (
    Response,
    Session,
    StreamingResponse,
    card,
    page,
    target,
)


UTF8 = "text/html; charset=UTF-8"
META_UTF8 = '<meta charset="utf-8">'
ONE = "<p class='pagination'>Results 1 – 1 of 1</p>"


def static_case(header=UTF8, meta="", cards=None, extra=ONE, encoding="utf-8"):
    body = page(card() if cards is None else cards, extra).replace("<head>", "<head>" + meta)
    body = body.replace("<title>Jobs</title>", "<title>Example</title>")
    response = Response(body, content_type=header)
    response.content = body.encode(encoding)
    return summarize(target(), response)


def summarize(configured, response):
    session = Session(response)
    report = CompanyCareersScanner(
        targets=[configured], session_factory=lambda: session, parent_source_mappings=[],
    ).scan()
    result = report.results[0]
    return {
        "health": result.scan_health,
        "absence": result.authoritative_for_absence,
        "inventory_complete": result.inventory_complete,
        "jobs": result.jobs_collected,
        "postings": [[job.job_id, job.title, job.url] for job in report.jobs],
        "reason": result.scan_completeness_reason,
        "error": result.error,
        "requests": len(session.calls),
    }


# PR #32 retired PR #31's additional charset and corruption checks.
# Keep the cases that exercise behavior in the restored parser.
CASES = {
    "http_latin1_meta_utf8": lambda: static_case(
        "text/html; charset=ISO-8859-1", '<meta charset="utf-8">',
        cards=card(title="Ingénieur – Montréal"),
    ),
    "http_utf8_meta_legacy_valid": lambda: static_case(
        UTF8, '<meta charset="windows-1252">', cards=card(title="Ingénieur – Montréal"),
        encoding="windows-1252",
    ),
    "legacy_meta_only": lambda: static_case(
        "text/html", '<meta charset="windows-1252">', cards=card(title="Ingénieur – Montréal"),
        encoding="windows-1252",
    ),
    "unlabelled_legacy": lambda: static_case(
        "text/html", cards=card(title="Ingénieur"), extra=ONE.replace("–", "-"),
        encoding="iso-8859-1",
    ),
    "legacy_http_only": lambda: static_case(
        "text/html; charset=ISO-8859-1", cards=card(title="Ingénieur – Montréal"),
        encoding="windows-1252",
    ),
    "unlabelled_utf8": lambda: static_case("text/html", cards=card(title="Ingénieur – Montréal")),
    "shift_jis_meta": lambda: static_case(
        "text/html; charset=unknown", '<meta charset="shift_jis">', cards=card(title="東京"),
        extra=ONE.replace("–", "-"), encoding="shift_jis",
    ),
    "literal_title": lambda: static_case(meta=META_UTF8, cards=card(title="Engineer � Montréal")),
    "literal_title_attribute": lambda: static_case(
        meta=META_UTF8, cards=card(title="").replace("href=", "aria-label='Engineer � Montréal' href="),
    ),
    "literal_unrelated": lambda: static_case(meta=META_UTF8, extra=ONE + "<footer>Footer � decoration</footer>"),
    "utf16_bom": lambda: static_case("text/html; charset=ISO-8859-1", encoding="utf-16"),
    "utf32_no_bom": lambda: static_case("text/html", encoding="utf-32-le"),
    "http_conflict_document": lambda: static_case(
        UTF8 + "; charset=windows-1252",
        '<meta http-equiv="Content-Type" content="text/html; charset=UTF-8">',
    ),
}


@pytest.mark.parametrize(
    "case,health,jobs",
    (
        ("http_latin1_meta_utf8", "complete", 1),
        ("http_utf8_meta_legacy_valid", "complete", 1),
        ("legacy_meta_only", "complete", 1),
        ("unlabelled_legacy", "complete", 1),
        ("legacy_http_only", "incomplete", 1),
        ("unlabelled_utf8", "incomplete", 1),
        ("shift_jis_meta", "complete", 1),
        ("literal_title", "complete", 1),
        ("literal_title_attribute", "complete", 1),
        ("literal_unrelated", "complete", 1),
        ("utf16_bom", "complete", 1),
        ("utf32_no_bom", "complete", 1),
        ("http_conflict_document", "complete", 1),
    ),
)
def test_static_charset(case, health, jobs):
    observed = CASES[case]()
    assert observed["health"] == health
    assert observed["absence"] is (health == "complete")
    assert observed["inventory_complete"] is (health == "complete")
    assert observed["jobs"] == jobs
    assert observed["requests"] == 1
    if case in {"literal_title", "literal_title_attribute"}:
        assert observed["postings"][0][1] == "Engineer � Montréal"
    if case in {"http_latin1_meta_utf8", "http_utf8_meta_legacy_valid"}:
        assert observed["postings"][0][1] == "Ingénieur – Montréal"


COMMENT_LISTINGS = {
    "TEKTELIC Communications": company_page("TEKTELIC Communications"),
    "Computer Modelling Group (CMG)": company_page("Computer Modelling Group (CMG)"),
    "H2O.ai": company_page("H2O.ai"),
    "Lightspeed Commerce": (
        "<html><body><ul class='filter__results__list'><li class='job'>"
        "<a href='/careers/job/engineer/678c4b79-5c18-4066-953b-2ee40e0d2741/"
        "?office=Toronto'><span class='job-title'>Engineer</span>"
        "<span class='job-office'>Toronto</span><span class='job-dept'>Engineering</span>"
        "</a></li></ul></body></html>"
    ),
    "Yaskawa Electric": (
        "<html><body><h1>Search Jobs - Yaskawa</h1><table><tbody class='table-data'><tr>"
        "<td>1</td><td><a href='http://recruiting.ultipro.com/YAS1000YAAMI/JobBoard/board/"
        "OpportunityDetail?opportunityId=f2b1b1af-27a1-4ac6-9bc3-87a66747a634'>"
        "Engineer</a></td><td>Mississauga, ON Canada</td><td>2026-09-29</td>"
        "<td>Engineering</td></tr></tbody></table></body></html>"
    ),
}


@pytest.mark.parametrize("content_type", ["text/html", UTF8], ids=["unlabelled", "http-utf8"])
@pytest.mark.parametrize("company", ["Example", *COMMENT_LISTINGS])
def test_static_html_comment_preserves_authoritative_completion(company, content_type):
    if company == "Example":
        configured = target()
        body = page(
            card() + card("456", href="/jobs/456"),
            "<p class='pagination'>Results 1 - 2 of 2</p>",
        )
        expected_count = 2
        expected_evidence = ("authoritative_total", 2)
    else:
        configured, = (
            item for item in configure_student_targets(
                load_target_companies(apply_reliability_repairs=True)
            ) if item.name == company
        )
        body = COMMENT_LISTINGS[company]
        expected_count = 1
        expected_evidence = ("configured_single_page_collection", True)

    body = body.replace("<body>", f"<body><!-- template marker --><h1>{company}</h1>", 1)
    response = StreamingResponse([body.encode("utf-8")])
    response.headers["content-type"] = content_type
    session = Session(response)
    report = CompanyCareersScanner(
        targets=[configured], session_factory=lambda: session, parent_source_mappings=[],
    ).scan()
    result, = report.results

    assert len(session.calls) == 1
    assert result.scan_health == "complete"
    assert result.scan_complete and result.inventory_complete
    assert result.jobs_collected == len(report.jobs) == result.total_available == expected_count
    assert (result.terminal_evidence_type, result.terminal_evidence_value) == expected_evidence
    assert result.terminal_page_observed
    assert result.authoritative_for_absence
    assert report.authoritative_source_scopes() == ((company, configured.source_scope),)


@pytest.mark.parametrize("apply_repairs", [False, True])
def test_imperial_oil_quarantine_preserves_existing_jobs(apply_repairs):
    configured, = (
        target for target in configure_student_targets(
            load_target_companies(apply_reliability_repairs=apply_repairs)
        ) if target.name == "Imperial Oil"
    )
    assert configured.platform == "manual_review"
    assert configured.source_activation == "quarantined"
    session_factory = Mock(side_effect=AssertionError("manual review opened an HTTP session"))
    report = CompanyCareersScanner(
        targets=[configured], session_factory=session_factory, parent_source_mappings=[],
    ).scan()
    result, = report.results
    session_factory.assert_not_called()
    assert result.status == CoverageStatus.MANUAL_REVIEW_REQUIRED
    assert result.error_type == "manual_review_required"
    assert result.source_activation_state == "quarantined"
    assert not result.authoritative_for_absence
    assert not result.inventory_complete
    assert not result.positive_inventory_usable
    assert not report.jobs
    assert report.authoritative_source_scopes() == ()

    as_of = datetime(2026, 12, 9, tzinfo=timezone.utc)
    config = load_freshness_config("config/freshness.yaml")
    scope = (configured.name, configured.source_scope)
    jobs = [
        {
            "job_id": f"static_html:jobs.exxonmobil.com:{job_id}",
            "title": "Fixture role",
            "company": configured.name,
            "url": f"https://jobs.exxonmobil.com/Imperial/job/Synthetic/{job_id}/",
            "source": "static_html:jobs.exxonmobil.com",
            "source_scope": configured.source_scope,
        }
        for job_id in (101, 102)
    ]
    seeded = reconcile_lifecycle(
        jobs, empty_freshness_state(), complete_companies=(),
        complete_source_scopes=[scope], as_of=as_of, config=config,
    )
    before = reconcile_lifecycle(
        jobs[:1], seeded.state, complete_companies=(),
        complete_source_scopes=[scope], as_of=as_of + timedelta(hours=6), config=config,
    )
    assert {row["lifecycle_status"] for row in before.state["jobs"].values()} == {
        "active", "possibly_missing",
    }
    after = reconcile_lifecycle(
        report.jobs, before.state, complete_companies=(),
        complete_source_scopes=report.authoritative_source_scopes(),
        as_of=as_of + timedelta(hours=12), config=config,
    )
    # The date-correction flag is emitted only when a job is observed.
    assert after.state["jobs"] == {
        key: {field: value for field, value in row.items() if field != "posting_date_corrected"}
        for key, row in before.state["jobs"].items()
    }
    assert after.transitions == ()


if __name__ == "__main__":
    print(json.dumps({name: run() for name, run in CASES.items()}, indent=2, ensure_ascii=False))
