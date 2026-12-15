import requests
import yaml

from src.scraper.company_careers.registry import load_target_companies
from src.scraper.company_careers.scanner import CompanyCareersScanner
from src.scraper.company_careers.workday_throttle import WorkdayThrottle






def test_hoopp_production_student_board_preserves_exact_bounds_and_proves_zero(monkeypatch):
    target, = (target for target in load_target_companies(apply_reliability_repairs=True)
               if target.name == "HOOPP")
    assert (target.max_pages, target.max_jobs) == (1, 20)
    calls = []

    def send(_adapter, request, **_kwargs):
        calls.append(request.url)
        response = requests.Response()
        response.url = request.url
        response.status_code = 200
        response._content = b'{"total":0,"jobPostings":[]}'
        response._content_consumed = True
        return response

    monkeypatch.setattr(requests.adapters.HTTPAdapter, "send", send)
    result, = CompanyCareersScanner(targets=[target], session_factory=WorkdayThrottle().session,
                                    parent_source_mappings=[]).scan().results
    assert result.authoritative_for_absence and result.jobs_collected == 0
    assert calls == ["https://hoopp.wd10.myworkdayjobs.com/wday/cxs/hoopp/HOOPPStudent/jobs"]
