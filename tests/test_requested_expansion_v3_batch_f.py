from __future__ import annotations

import unittest


from src.scraper.company_careers.adapters import static_html
from src.scraper.company_careers.models import AdapterError, CompanyTarget


class Response:
    def __init__(self, content: str, *, url: str = "https://example.test/jobs"):
        self.status_code = 200
        self.url = url
        self.content = content.encode()
        self.text = content
        self.headers = {"content-type": "text/html; charset=utf-8"}


class Session:
    def __init__(self, response: Response):
        self.response = response

    def get(self, _url: str, **_kwargs: object) -> Response:
        return self.response


class RequestedExpansionV3BatchFAdapterTests(unittest.TestCase):
    def test_12_static_html_supports_reviewed_reference_url_attribute(self):
        body = """<html><body><main id='jobs'><article class='card'>
            <h2>Intern</h2><span class='place'>Remote</span>
            <div class='share' data-share='/job-detail/RAK'></div>
            </article></main></body></html>"""
        target = CompanyTarget.from_dict({
            "name": "Example", "platform": "static_html", "careers_url": "https://jobs.example.test/",
            "listing_url": "https://jobs.example.test/jobs", "endpoint_variant": "server_rendered_cards",
            "listing_selector": "#jobs", "job_card_selector": ".card", "title_selector": "h2",
            "location_selector": ".place", "detail_link_selector": ".share",
            "reference_url_attribute": "data-share", "external_id_regex": r"/job-detail/([^/]+)$",
            "allowed_apply_hosts": ["jobs.example.test"], "max_pages": 1, "max_jobs": 20,
        })
        jobs = static_html.fetch_jobs(Session(Response(body, url="https://jobs.example.test/jobs")), target)
        self.assertEqual(jobs[0].job_id, "static_html:jobs.example.test:RAK")
        self.assertEqual(jobs[0].url, "https://jobs.example.test/job-detail/RAK")

    def test_13_static_html_only_upgrades_same_host_allowlisted_http_urls(self):
        body = """<html><body><main id='jobs'><article class='card'>
            <h2>Engineer</h2><a class='detail' href='http://jobs.example.test/job/JR42'>Details</a>
            </article></main></body></html>"""
        data = {
            "name": "Example", "platform": "static_html", "careers_url": "https://jobs.example.test/",
            "listing_url": "https://jobs.example.test/jobs", "endpoint_variant": "server_rendered_cards",
            "listing_selector": "#jobs", "job_card_selector": ".card", "title_selector": "h2",
            "detail_link_selector": ".detail", "external_id_regex": r"/(JR[0-9]+)$",
            "allowed_apply_hosts": ["jobs.example.test"], "max_pages": 1, "max_jobs": 20,
        }
        jobs = static_html.fetch_jobs(Session(Response(body, url=data["listing_url"])), CompanyTarget.from_dict(data))
        self.assertEqual(jobs[0].url, "https://jobs.example.test/job/JR42")
        hostile = body.replace("jobs.example.test/job", "other.example.test/job")
        with self.assertRaisesRegex(AdapterError, "allowed-host"):
            static_html.fetch_jobs(Session(Response(hostile, url=data["listing_url"])), CompanyTarget.from_dict(data))


if __name__ == "__main__":
    unittest.main()
