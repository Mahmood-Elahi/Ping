import unittest


from src.scraper.company_careers.adapters import static_html, workday
from src.scraper.company_careers.models import CompanyTarget


class _Response:
    status_code = 200
    headers = {"content-type": "text/html; charset=utf-8"}

    def __init__(self, url: str, content: bytes):
        self.url = url
        self.content = content


class _Session:
    def __init__(self, response: _Response):
        self.response = response

    def get(self, *args, **kwargs):
        return self.response


class AlbertaEnergyExpansionV1BatchATests(unittest.TestCase):
    def test_workday_path_is_the_stable_fallback_not_presentation_metadata(self):
        self.assertEqual(
            workday._stable_job_id(["Ontario"], "/job/Toronto/Engineer_R0039000"),
            "R0039000",
        )
        self.assertEqual(
            workday._stable_job_id(["Ontario"], "/job/Toronto/Engineer_Ontario"),
            "Engineer_Ontario",
        )
        self.assertEqual(
            workday._location("", ["Ontario"], "Engineer_Ontario", "/job/Toronto/Engineer_Ontario"),
            "Ontario",
        )

    def test_static_html_fixed_location_is_used_only_when_listing_has_none(self):
        url = "https://careers.example.test/jobs"
        response = _Response(
            url,
            b"<html><body><main class='jobs'><article data-id='7'>"
            b"<h2><a href='/jobs/7'>Project Engineer</a></h2>"
            b"</article></main></body></html>",
        )
        target = CompanyTarget.from_dict({
            "name": "Example Energy", "platform": "static_html", "careers_url": url,
            "listing_url": url, "endpoint_variant": "server_rendered_cards",
            "listing_selector": ".jobs", "job_card_selector": "article",
            "title_selector": "h2 a", "detail_link_selector": "h2 a",
            "external_id_attribute": "data-id", "fixed_location": "Calgary, Alberta, Canada",
            "allowed_apply_hosts": ["careers.example.test"], "max_pages": 1, "max_jobs": 20,
        })
        jobs = static_html.fetch_jobs(_Session(response), target)
        self.assertEqual(len(jobs), 1)
        self.assertEqual(jobs[0].location, "Calgary, Alberta, Canada")
        self.assertEqual(jobs[0].offices, ["Calgary, Alberta, Canada"])


if __name__ == "__main__":
    unittest.main()
