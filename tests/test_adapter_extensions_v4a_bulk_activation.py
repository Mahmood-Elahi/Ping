from __future__ import annotations

import json
import unittest

from unittest.mock import patch


from src.scraper.company_careers import scanner
from src.scraper.company_careers.adapters import eightfold, icims, oracle_recruiting, static_html
from src.scraper.company_careers.models import AdapterError, CompanyTarget


class Response:
    def __init__(self, text="", *, status=200, content_type="text/html", payload=None, url="https://jobs.test/list"):
        self.status_code = status
        self.headers = {"content-type": content_type}
        self.url = url
        self._payload = payload
        self.text = json.dumps(payload) if payload is not None and not text else text
        self.content = self.text.encode("utf-8")

    def json(self):
        if isinstance(self._payload, Exception):
            raise self._payload
        return self._payload if self._payload is not None else json.loads(self.text)


class Session:
    def __init__(self, responses):
        self.responses = list(responses)
        self.calls = []

    def get(self, url, **kwargs):
        self.calls.append(("get", url, kwargs))
        response = self.responses.pop(0)
        response.url = url
        return response

    def post(self, url, **kwargs):
        self.calls.append(("post", url, kwargs))
        return self.responses.pop(0)


def static_entry(**overrides):
    value = {
        "name": "Example", "platform": "static_html",
        "careers_url": "https://jobs.test/list", "listing_url": "https://jobs.test/list",
        "endpoint_variant": "server_rendered_cards", "listing_selector": "main.jobs",
        "job_card_selector": "article.job", "title_selector": "h2",
        "location_selector": "span.location", "department_selector": "span.department",
        "detail_link_selector": "a[href]", "external_id_regex": r"/job/([0-9]+)",
        "allowed_apply_hosts": ["jobs.test"], "max_pages": 1, "max_jobs": 20,
        "max_response_bytes": 3_000_000,
    }
    value.update(overrides)
    return value


def card(job_id="1", host="jobs.test", title="Engineer"):
    return (
        f"<article class='job'><h2>{title}</h2><span class='location'>Calgary</span>"
        f"<span class='department'>Engineering</span>"
        f"<a href='https://{host}/job/{job_id}'>Apply</a></article>"
    )


def page(cards="", *, empty=False):
    marker = "<p class='empty'>No jobs</p>" if empty else ""
    return Response(f"<html><title>Jobs</title><main class='jobs'>{cards}{marker}</main></html>")


class AdapterExtensionsV4ABulkActivationTests(unittest.TestCase):


    @patch.object(static_html.time, "sleep", return_value=None)
    def test_24_repeated_page_termination(self, _sleep):
        entry = static_entry(max_pages=2, pagination_url_template="https://jobs.test/list?page={page}")
        session = Session([page(card("1")), page(card("1"))])
        static_html.fetch_jobs(session, CompanyTarget.from_dict(entry), 5)
        self.assertEqual(session.static_html_pagination["stop_reason"], "repeated_page")


    @patch.object(static_html.time, "sleep", return_value=None)
    def test_26_conflicting_repeated_id_fails_closed(self, _sleep):
        entry = static_entry(max_pages=2, pagination_url_template="https://jobs.test/list?page={page}")
        session = Session([page(card("1")), page(card("1") + card("1", title="Duplicate"))])
        with self.assertRaisesRegex(AdapterError, "identity_conflict"):
            static_html.fetch_jobs(session, CompanyTarget.from_dict(entry), 5)
        self.assertEqual(session.static_html_pagination["stop_reason"], "conflicting_stable_id")


    def test_28_unpaginated_listing_does_not_claim_complete_at_job_limit(self):
        cards = "".join(card(str(index)) for index in range(25))
        session = Session([page(cards)])
        jobs = static_html.fetch_jobs(
            session, CompanyTarget.from_dict(static_entry()), 5
        )
        self.assertEqual(len(jobs), 25)
        self.assertFalse(session.static_html_pagination["scan_complete"])
        self.assertEqual(
            session.static_html_pagination["scan_completeness_reason"],
            "no_pagination_configured",
        )

    @patch.object(static_html.time, "sleep", return_value=None)
    def test_29_bounded_retry_enforcement(self, _sleep):
        session = Session([Response("", status=503), Response("", status=503)])
        with self.assertRaisesRegex(AdapterError, "HTTP 503"):
            static_html.fetch_jobs(session, CompanyTarget.from_dict(static_entry()), 5)
        self.assertEqual(len(session.calls), 2)


    def test_32_production_scanner_dispatch_is_used(self):
        self.assertIs(scanner.ADAPTERS["oracle_recruiting"], oracle_recruiting.fetch_jobs)
        self.assertIs(scanner.ADAPTERS["icims"], icims.fetch_jobs)
        self.assertIs(scanner.ADAPTERS["eightfold"], eightfold.fetch_jobs)
        self.assertIs(scanner.ADAPTERS["static_html"], static_html.fetch_jobs)


    def test_36_unsupported_variants_continue_failing_closed(self):
        with self.assertRaisesRegex(AdapterError, "unsupported variant"):
            static_html.validate_target(CompanyTarget.from_dict(static_entry(endpoint_variant="company_special")))


if __name__ == "__main__":
    unittest.main()
