"""Exercise finalizer authority with deterministic static and rendered HTML."""
import json

import pytest

from src.scraper.company_careers.models import AdapterError
from src.scraper.company_careers.registry import load_target_companies
from src.scraper.company_careers.scanner import CompanyCareersScanner
from src.scraper.company_careers.student_roles import configure_student_targets
from tests.test_browser_collector import Page, batch_for, rendered_page, target as browser_target
from tests.test_static_html_adapter import Response, Session, card, page, target


UTF8 = "text/html; charset=UTF-8"
META_UTF8 = '<meta charset="utf-8">'
ONE = "<p class='pagination'>Results 1 – 1 of 1</p>"


def static_case(header=UTF8, meta="", cards=None, extra=ONE, suffix=b"", encoding="utf-8", **overrides):
    body = page(card() if cards is None else cards, extra).replace("<head>", "<head>" + meta)
    response = Response(body, content_type=header)
    response.content = body.encode(encoding) + suffix
    return summarize(target(**overrides), response)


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
        "total": session.static_html_pagination.get("total_available"),
        "reason": result.scan_completeness_reason,
        "error": result.error,
        "requests": len(session.calls),
    }


def imperial(meta, total):
    configured = next(
        item for item in configure_student_targets(load_target_companies(apply_reliability_repairs=True))
        if item.name == "Imperial Oil"
    )
    body = (
        f"<html><head>{meta}</head><body><h1>Imperial</h1>"
        f'<div class="pagination">Results 1 – 1 of {total}</div>'
        '<table id="searchresults"><tr class="data-row"><td>'
        '<a class="jobTitle-link" href="/Imperial/job/Calgary-Test/101/">'
        'Synthetic role</a></td><td class="colLocation">'
        '<span class="jobLocation">Calgary</span></td></tr></table></body></html>'
    )
    return summarize(configured, Response(body, url=configured.listing_url, content_type=UTF8))


def rendered(heading, job_title):
    dom = rendered_page(f"<a class='job' href='/jobs/123'>{job_title}</a>" + ONE).replace(
        "<head><title>Example Careers", f"<head><meta charset='shift_jis'><title>{heading}"
    )
    configured = browser_target(browser_identity_regex="Équipe Montréal")
    batch, _, _ = batch_for(Page(dom))
    with batch:
        try:
            jobs = batch.fetch_jobs(configured)
        except AdapterError as exc:
            return {"complete": False, "error": str(exc), "postings": []}
    return {
        "complete": batch.last_run["static_parser"]["scan_complete"],
        "postings": [[job.job_id, job.title, job.url] for job in jobs],
    }


CASES = {
    "imperial_http_only_two": lambda: imperial("", 2),
    "imperial_unusable_meta_two": lambda: imperial('<meta charset="unsupported">', 2),
    "imperial_meta_one": lambda: imperial('<meta charset="utf-8">', 1),
    "imperial_meta_two": lambda: imperial('<meta charset="utf-8">', 2),
    "http_latin1_meta_utf8": lambda: static_case(
        "text/html; charset=ISO-8859-1", '<meta charset="utf-8">',
        cards=card(title="Ingénieur – Montréal"),
    ),
    "http_utf8_meta_legacy_ambiguous": lambda: static_case(
        UTF8, '<meta charset="windows-1252">', cards=card(title="Ingénieur – Montréal"),
    ),
    "http_utf8_meta_legacy_ambiguous_ascii_total": lambda: static_case(
        UTF8, '<meta charset="windows-1252">', cards=card(title="Ingénieur – Montréal"),
        extra=ONE.replace("–", "-"),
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
    "literal_pagination": lambda: static_case(
        extra="<p class='pagination'>Results 1 – 1 of 1�0</p>",
        next_page_selector="a.next",
    ),
    "literal_terminal_control": lambda: static_case(
        extra="<button class='next' aria-disabled='true'>Ne�t</button>",
    ),
    "literal_employer": lambda: static_case(
        meta=META_UTF8,
        cards=card().replace("</article>", "<span class='brand'>Example�</span></article>"),
        job_attribution_selector="span.brand", job_attribution_regex="Example.*",
    ),
    "literal_stable_id": lambda: static_case(meta=META_UTF8, cards=card(job_id="12�3")),
    "literal_apply_url": lambda: static_case(meta=META_UTF8, cards=card(href="/jobs/12%EF%BF%BD3")),
    "invalid_http_utf8": lambda: static_case(extra=ONE.replace("–", "-"), suffix=b"\xff"),
    "invalid_meta_utf8": lambda: static_case("text/html", '<meta charset="utf-8">', suffix=b"\xff"),
    "null_in_document": lambda: static_case(meta=META_UTF8, extra=ONE + "<footer>Footer\x00text</footer>"),
    "utf16_bom": lambda: static_case("text/html; charset=ISO-8859-1", encoding="utf-16"),
    "utf16_bom_null": lambda: static_case(encoding="utf-16", extra=ONE + "<footer>\x00</footer>"),
    "utf32_no_bom": lambda: static_case("text/html", encoding="utf-32-le"),
    "http_conflict": lambda: static_case(UTF8 + "; charset=windows-1252"),
    "http_conflict_combined": lambda: static_case(UTF8 + ", text/html; charset=windows-1252"),
    "http_conflict_document": lambda: static_case(
        UTF8 + "; charset=windows-1252",
        '<meta http-equiv="Content-Type" content="text/html; charset=UTF-8">',
    ),
    "http_same_aliases": lambda: static_case(UTF8 + "; charset=utf8"),
    "rendered_stale_meta": lambda: rendered("Équipe Montréal", "Développeur – Montréal"),
    "rendered_employer": lambda: rendered("Équipe Montréal�", "Développeur"),
}


@pytest.mark.parametrize(
    "case,health,jobs",
    (
        ("imperial_http_only_two", "incomplete", 1),
        ("imperial_unusable_meta_two", "incomplete", 1),
        ("imperial_meta_one", "complete", 1),
        ("imperial_meta_two", "incomplete", 1),
        ("http_latin1_meta_utf8", "complete", 1),
        ("http_utf8_meta_legacy_ambiguous", "failed", 0),
        ("http_utf8_meta_legacy_ambiguous_ascii_total", "failed", 0),
        ("http_utf8_meta_legacy_valid", "complete", 1),
        ("legacy_meta_only", "complete", 1),
        ("unlabelled_legacy", "complete", 1),
        ("legacy_http_only", "incomplete", 1),
        ("unlabelled_utf8", "incomplete", 1),
        ("shift_jis_meta", "complete", 1),
        ("literal_title", "complete", 1),
        ("literal_title_attribute", "complete", 1),
        ("literal_unrelated", "complete", 1),
        ("literal_pagination", "incomplete", 1),
        ("literal_terminal_control", "incomplete", 1),
        ("literal_employer", "failed", 0),
        ("literal_stable_id", "failed", 0),
        ("literal_apply_url", "failed", 0),
        ("invalid_http_utf8", "failed", 0),
        ("invalid_meta_utf8", "failed", 0),
        ("null_in_document", "failed", 0),
        ("utf16_bom", "complete", 1),
        ("utf16_bom_null", "failed", 0),
        ("utf32_no_bom", "complete", 1),
        ("http_conflict", "failed", 0),
        ("http_conflict_combined", "failed", 0),
        ("http_conflict_document", "complete", 1),
        ("http_same_aliases", "complete", 1),
    ),
)
def test_static_charset(case, health, jobs):
    observed = CASES[case]()
    assert observed["health"] == health
    assert observed["absence"] is (health == "complete")
    assert observed["inventory_complete"] is (health == "complete")
    assert observed["jobs"] == jobs
    assert observed["requests"] == 1
    if case.startswith("imperial"):
        assert observed["total"] == (1 if case == "imperial_meta_one" else 2)
        assert observed["postings"][0][0].endswith(":101")
    if case in {"literal_title", "literal_title_attribute"}:
        assert observed["postings"][0][1] == "Engineer � Montréal"
    if case in {"http_latin1_meta_utf8", "http_utf8_meta_legacy_valid"}:
        assert observed["postings"][0][1] == "Ingénieur – Montréal"


def test_rendered_stale_metadata_and_corrupt_employer():
    clean = CASES["rendered_stale_meta"]()
    assert clean["complete"]
    assert clean["postings"][0][1] == "Développeur – Montréal"
    corrupted = CASES["rendered_employer"]()
    assert not corrupted["complete"]
    assert "company identity" in corrupted["error"]


if __name__ == "__main__":
    print(json.dumps({name: run() for name, run in CASES.items()}, indent=2, ensure_ascii=False))
