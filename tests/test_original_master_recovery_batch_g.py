from __future__ import annotations

import unittest


from src.scraper.company_careers.adapters import smartrecruiters, static_html
from src.scraper.company_careers.models import AdapterError, CompanyTarget


class Response:
    def __init__(self, body: str, *, url: str):
        self.status_code = 200
        self.url = url
        self.content = body.encode()
        self.text = body
        self.headers = {"content-type": "text/html; charset=utf-8"}
        self.history = []


class Session:
    def __init__(self, response: Response):
        self.response = response

    def get(self, _url: str, **_kwargs: object) -> Response:
        return self.response


class OriginalMasterRecoveryBatchGAdapterTests(unittest.TestCase):
    def test_14_static_html_supports_comma_locations_and_intermediate_nth_child(self):
        body = """<html><body><table class='jobs'><tbody class='table-data'><tr>
            <td>1</td><td><a href='/job?opportunityId=12345678-1234-1234-1234-123456789012'>Engineer</a></td>
            <td class='cities'>Mason</td><td class='state'>OH</td><td>Engineering</td>
            </tr></tbody></table></body></html>"""
        target = CompanyTarget.from_dict({
            "name": "Example", "platform": "static_html",
            "careers_url": "https://jobs.example.test/jobs",
            "listing_url": "https://jobs.example.test/jobs",
            "endpoint_variant": "server_rendered_cards", "listing_selector": "table.jobs",
            "job_card_selector": "tbody.table-data tr",
            "title_selector": "td:nth-child(2) a[href*=opportunityId=]",
            "location_selector": "td.cities, td.state",
            "department_selector": "td:nth-child(5)",
            "detail_link_selector": "td:nth-child(2) a[href*=opportunityId=]",
            "external_id_regex": r"opportunityId=([0-9a-f-]{36})",
            "allowed_apply_hosts": ["jobs.example.test"], "max_pages": 1, "max_jobs": 20,
        })
        jobs = static_html.fetch_jobs(
            Session(Response(body, url="https://jobs.example.test/jobs")), target,
        )
        self.assertEqual((jobs[0].title, jobs[0].location), ("Engineer", "Mason | OH"))
        self.assertTrue(jobs[0].job_id.endswith(":12345678-1234-1234-1234-123456789012"))

    def test_15_smartrecruiters_accepts_corroborated_legacy_numeric_ids_only(self):
        self.assertEqual(smartrecruiters._posting_id("110706947"), "110706947")
        self.assertEqual(smartrecruiters._posting_id("82885838"), "82885838")
        for invalid in ("12345", "1234567890123456789", "ABC12345"):
            with self.subTest(invalid=invalid), self.assertRaises(AdapterError):
                smartrecruiters._posting_id(invalid)


if __name__ == "__main__":
    unittest.main()
