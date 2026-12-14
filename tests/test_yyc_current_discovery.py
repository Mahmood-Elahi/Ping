import pytest

from src.scraper.company_careers.adapters.static_html import YYC_OPPORTUNITIES
from src.scraper.company_careers.registry import load_target_companies
from src.scraper.company_careers.scanner import CompanyCareersScanner
from tests.test_static_html_adapter import Response


def page(path="Opportunity.aspx?JobId=1221", marker="Req #1221", title="OpportunitiesYYC Careers Page"):
    return f"""<html><head><title>{title}</title></head><body>
    <section id="page"><div><h2><span>Current Opportunities</span></h2>
    <div><p><b><a href="{path}" data-job-id="{marker}">Accounting Technician</a></b></p></div>
    <p>The Calgary Airport Authority</p></div><div><h2>Airport Partners</h2>
    <div><a href="Opportunity.aspx?JobId=9999" data-job-id="Req #9999">Partner Role</a></div></div>
    </section></body></html>"""


def scan(markup, *, code=200, final_url=YYC_OPPORTUNITIES):
    class Session:
        def get(self, url, **options):
            assert url == YYC_OPPORTUNITIES and options["allow_redirects"] is False
            return Response(markup, status=code, url=final_url)

    target = next(t for t in load_target_companies(apply_reliability_repairs=True)
                  if t.name == "YYC Calgary Airport Authority")
    return CompanyCareersScanner(targets=[target], session=Session(), parent_source_mappings=[]).scan()


def test_yyc_recovers_exact_current_posting_with_zero_absence_authority():
    report = scan(page())
    assert [job.job_id for job in report.normalized_jobs] == ["static_html:yyc.careers:1221"]
    assert report.results[0].source_health_code == "healthy_discovery_only"
    assert report.authoritative_source_scopes() == ()
    assert report.protected_source_keys_by_scope() == {}


@pytest.mark.parametrize("markup", [
    page(path="Other.aspx?JobId=1221"),
    page(marker="Req #1222"),
    page(title="Foreign Careers"),
    page().replace("The Calgary Airport Authority", "Foreign employer"),
    page().replace("Current Opportunities", "Other Opportunities"),
])
def test_unbound_yyc_inventory_is_unusable(markup):
    report = scan(markup)
    assert report.normalized_jobs == []
    assert report.authoritative_source_scopes() == ()


@pytest.mark.parametrize("code,url", [(302, YYC_OPPORTUNITIES), (200, YYC_OPPORTUNITIES + "?filter=all")])
def test_yyc_rejects_redirect_or_route_change(code, url):
    assert scan(page(), code=code, final_url=url).normalized_jobs == []
