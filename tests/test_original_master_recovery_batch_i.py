from __future__ import annotations

import html as html_module
import json
import unittest


from src.scraper.company_careers.adapters import embedded_data
from src.scraper.company_careers.models import AdapterError, CompanyTarget


class Response:
    def __init__(
        self,
        body: str,
        *,
        url: str = "https://jobs.example.com/board",
        content_type: str = "text/html",
    ) -> None:
        self.status_code = 200
        self.url = url
        self.content = body.encode("utf-8")
        self.text = body
        self.headers = {"content-type": content_type}
        self.history: list[object] = []


class HtmlAttributeJsonAdapterTests(unittest.TestCase):
    @staticmethod
    def target(**changes: object) -> CompanyTarget:
        values: dict[str, object] = {
            "name": "Example",
            "platform": "javascript_embedded_data",
            "listing_url": "https://jobs.example.com/board",
            "endpoint_variant": "html_attribute_json",
            "embedded_script_selector": "input#init-data",
            "reference_url_attribute": "value",
            "embedded_json_path": "jobs",
            "id_field": "id",
            "title_field": "title",
            "location_fields": ["location.address", "location.country"],
            "url_field": "id",
            "date_field": "updatedAt",
            "department_field": "department.name",
            "job_attribution_field": "orgId",
            "job_attribution_regex": r"^example$",
            "allowed_source_hosts": ["jobs.example.com"],
            "allowed_apply_hosts": ["jobs.example.com"],
            "apply_url_template": "https://jobs.example.com/board?hash=%23%2Fjob%2F{id}",
            "max_pages": 1,
            "max_jobs": 2,
        }
        values.update(changes)
        return CompanyTarget(**values)

    @staticmethod
    def page(jobs: list[dict], *, duplicate: bool = False) -> str:
        value = html_module.escape(json.dumps({"jobs": jobs}), quote=True)
        element = f'<input id="init-data" value="{value}">'
        return f"<html><body>{element}{element if duplicate else ''}</body></html>"

    @staticmethod
    def job(identifier: str = "stable-1", organization: str = "example") -> dict:
        return {
            "orgId": organization,
            "id": identifier,
            "title": "Engineering Intern",
            "updatedAt": "2026-08-11T00:00:00Z",
            "location": {"address": "Waterloo", "country": "Canada"},
            "department": {"name": "Engineering"},
        }

    def test_reviewed_attribute_normalizes_stable_job_fields(self) -> None:
        body = self.page([self.job()])

        class Session:
            def get(self, url: str, **_kwargs: object) -> Response:
                return Response(body, url=url)

        session = Session()
        jobs = embedded_data.fetch_jobs(session, self.target(), 5)  # type: ignore[arg-type]
        self.assertEqual(1, len(jobs))
        self.assertTrue(jobs[0].job_id.endswith(":stable-1"))
        self.assertEqual("Waterloo | Canada", jobs[0].location)
        self.assertEqual(["Engineering"], jobs[0].departments)
        self.assertIn("hash=%23%2Fjob%2Fstable-1", jobs[0].url)

    def test_every_row_requires_exact_attribution(self) -> None:
        body = self.page([self.job(organization="unrelated")])

        class Session:
            def get(self, url: str, **_kwargs: object) -> Response:
                return Response(body, url=url)

        with self.assertRaisesRegex(AdapterError, "exact source attribution"):
            embedded_data.fetch_jobs(Session(), self.target(), 5)  # type: ignore[arg-type]

    def test_selector_must_match_exactly_once(self) -> None:
        body = self.page([self.job()], duplicate=True)

        class Session:
            def get(self, url: str, **_kwargs: object) -> Response:
                return Response(body, url=url)

        with self.assertRaisesRegex(AdapterError, "match exactly once"):
            embedded_data.fetch_jobs(Session(), self.target(), 5)  # type: ignore[arg-type]

    def test_redirect_to_unreviewed_source_host_fails_closed(self) -> None:
        body = self.page([self.job()])

        class Session:
            def get(self, _url: str, **_kwargs: object) -> Response:
                return Response(body, url="https://other.example.net/board")

        with self.assertRaisesRegex(AdapterError, "outside allowed source hosts"):
            embedded_data.fetch_jobs(Session(), self.target(), 5)  # type: ignore[arg-type]

    def test_empty_reviewed_job_list_proves_zero_collection(self) -> None:
        body = self.page([])

        class Session:
            def get(self, url: str, **_kwargs: object) -> Response:
                return Response(body, url=url)

        session = Session()
        self.assertEqual([], embedded_data.fetch_jobs(session, self.target(), 5))  # type: ignore[arg-type]
        self.assertTrue(session.embedded_data_pagination["zero_job_contract"])  # type: ignore[attr-defined]
        self.assertEqual(
            "validated_zero_jobs",
            session.embedded_data_pagination["stop_reason"],  # type: ignore[attr-defined]
        )

    def test_variant_requires_attribute_source_hosts_and_attribution(self) -> None:
        for changes in (
            {"reference_url_attribute": None},
            {"allowed_source_hosts": []},
            {"job_attribution_field": None},
        ):
            with self.subTest(changes=changes):
                with self.assertRaises(AdapterError):
                    embedded_data.validate_target(self.target(**changes))


if __name__ == "__main__":
    unittest.main()
