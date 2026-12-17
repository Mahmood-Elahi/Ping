from __future__ import annotations

import json
import unittest

import requests


from src.scraper.company_careers.adapters import deel, talentbrew, teamtailor
from src.scraper.company_careers.models import (
    AdapterError,
    CompanyTarget,
    source_scan_metadata,
)


class Response:
    def __init__(self, value, *, status=200, url="https://jobs.test", content_type="text/html"):
        self.status_code = status
        self.url = url
        self.text = json.dumps(value) if isinstance(value, (dict, list)) else str(value)
        self.content = self.text.encode("utf-8")
        self.headers = {"content-type": content_type}

    def json(self):
        return json.loads(self.text)


class Session:
    def __init__(self, responses):
        self.responses = list(responses)
        self.calls = []

    def get(self, url, **kwargs):
        self.calls.append((url, kwargs))
        if not self.responses:
            raise AssertionError(f"Unexpected GET {url}")
        value = self.responses.pop(0)
        if isinstance(value, BaseException):
            raise value
        return value


def teamtailor_target(**overrides):
    values = {
        "name": "Example Semiconductor",
        "platform": "teamtailor",
        "listing_url": "https://careers.example.test/jobs",
        "endpoint_variant": teamtailor.ENDPOINT_VARIANT,
        "identity_regex": r"Example Semiconductor",
        "allowed_apply_hosts": ["careers.example.test"],
        "max_pages": 1,
        "max_jobs": 20,
    }
    values.update(overrides)
    return CompanyTarget.from_dict(values)


def talentbrew_target(**overrides):
    values = {
        "name": "Example Networks",
        "platform": "talentbrew",
        "listing_url": "https://jobs.example.test/search-jobs/",
        "endpoint_variant": talentbrew.ENDPOINT_VARIANT,
        "identity_regex": r"Example Networks",
        "allowed_apply_hosts": ["jobs.example.test"],
        "max_pages": 1,
        "max_jobs": 20,
    }
    values.update(overrides)
    return CompanyTarget.from_dict(values)


def deel_target(**overrides):
    values = {
        "name": "Example Carbon",
        "platform": "deel",
        "tenant": "example-carbon",
        "listing_url": "https://jobs.deel.test/example-carbon",
        "endpoint_variant": deel.ENDPOINT_VARIANT,
        "identity_regex": r"Example Carbon Technologies",
        "allowed_apply_hosts": ["jobs.deel.test"],
        "max_pages": 1,
        "max_jobs": 20,
    }
    values.update(overrides)
    return CompanyTarget.from_dict(values)


class GenericAdapterTests(unittest.TestCase):
    def test_teamtailor_normalizes_standard_cards(self):
        body = """<html><title>Example Semiconductor jobs</title><body>
        <ul id="jobs_list_container"><li><a href="/jobs/8190875-firmware-engineer">
        Firmware Engineer Intern</a><span class="text-base"><span>Engineering</span>
        <span class="mx-[2px]">·</span><span>Trondheim</span></span></li></ul></body></html>"""
        jobs = teamtailor.fetch_jobs(
            Session([Response(body, url="https://careers.example.test/jobs")]),
            teamtailor_target(),
        )
        self.assertEqual(jobs[0].job_id, "teamtailor:careers.example.test:8190875")
        self.assertEqual(jobs[0].title, "Firmware Engineer Intern")
        self.assertEqual(jobs[0].location, "Trondheim")
        self.assertEqual(jobs[0].url, "https://careers.example.test/jobs/8190875-firmware-engineer")

    def test_teamtailor_exact_limit_with_no_next_is_complete(self):
        cards = "".join(
            f"<li><a href='/jobs/{8190000 + index}-engineer'>Engineer {index}</a>"
            "<span class='text-base'><span>Engineering</span>"
            "<span class='mx-[2px]'>Â·</span><span>Trondheim</span></span></li>"
            for index in range(20)
        )
        body = (
            "<html><title>Example Semiconductor jobs</title><body>"
            f"<ul id='jobs_list_container'>{cards}</ul></body></html>"
        )
        session = Session([Response(body, url="https://careers.example.test/jobs")])
        jobs = teamtailor.fetch_jobs(session, teamtailor_target())
        metadata = source_scan_metadata(session)

        self.assertEqual(len(jobs), 20)
        self.assertTrue(metadata["scan_complete"])
        self.assertEqual(metadata["stop_reason"], "no_next_page")
        self.assertEqual(metadata["source_identity_status"], "validated")

    def test_teamtailor_over_limit_page_remains_incomplete(self):
        cards = "".join(
            f"<li><a href='/jobs/{8190000 + index}-engineer'>Engineer {index}</a>"
            "<span class='text-base'><span>Engineering</span>"
            "<span class='mx-[2px]'>Â·</span><span>Trondheim</span></span></li>"
            for index in range(21)
        )
        body = (
            "<html><title>Example Semiconductor jobs</title><body>"
            f"<ul id='jobs_list_container'>{cards}</ul></body></html>"
        )
        session = Session([Response(body, url="https://careers.example.test/jobs")])
        self.assertEqual(len(teamtailor.fetch_jobs(session, teamtailor_target())), 20)
        self.assertFalse(source_scan_metadata(session)["scan_complete"])

    def test_talentbrew_deduplicates_responsive_cards_by_stable_id(self):
        card = """<a data-job-id="98062537056" href="/job/calgary/engineer/1/98062537056">
        <h2>Systems Engineer</h2><span class="job-location">Calgary, Alberta</span>
        <span class="job-category">Engineering</span></a>"""
        body = f"<html><title>Example Networks careers</title><section id='search-results'>{card}{card}</section></html>"
        jobs = talentbrew.fetch_jobs(
            Session([Response(body, url="https://jobs.example.test/search-jobs/")]),
            talentbrew_target(),
        )
        self.assertEqual(len(jobs), 1)
        self.assertEqual(jobs[0].job_id, "talentbrew:jobs.example.test:98062537056")
        self.assertEqual(jobs[0].location, "Calgary, Alberta")

    def test_talentbrew_active_next_conflicting_with_final_page_is_incomplete(self):
        first_card = """<a data-job-id="1" href="/job/one/1"><h2>Engineer One</h2><span class="job-location">Calgary</span></a>"""
        second_card = """<a data-job-id="2" href="/job/two/2"><h2>Engineer Two</h2><span class="job-location">Edmonton</span></a>"""
        first = f"""<html><title>Example Networks careers</title>
        <section id='search-results'>{first_card}</section>
        <nav class='pagination'>Page 1 of 1 <a class='next' href='/page/2'>Next</a></nav></html>"""
        second = f"""<html><title>Example Networks careers</title>
        <section id='search-results'>{second_card}</section></html>"""
        session = Session(
            [
                Response(first, url="https://jobs.example.test/search-jobs/"),
                Response(second, url="https://jobs.example.test/page/2"),
            ]
        )

        self.assertEqual(len(talentbrew.fetch_jobs(session, talentbrew_target())), 2)
        metadata = source_scan_metadata(session)
        self.assertFalse(metadata["scan_complete"])
        self.assertEqual(
            metadata["scan_completeness_reason"],
            "conflicting_pagination_evidence",
        )

    def test_deel_itemlist_and_jobposting_are_exact_and_bounded(self):
        job_id = "21faddcf-7ad7-43f3-83b6-8a5615416aa2"
        url = f"https://jobs.deel.test/example-carbon/job-details/{job_id}/overview"
        listing = f"""<html><script type="application/ld+json">{{"@type":"Organization",
        "name":"Example Carbon Technologies","url":"https://jobs.deel.test/example-carbon"}}</script>
        <script type="application/ld+json">{{"@type":"ItemList","itemListElement":[{{"@type":"ListItem",
        "position":1,"url":"{url}"}}]}}</script></html>"""
        detail = f"""<html><script type="application/ld+json">{{"@type":"JobPosting",
        "title":"Process Engineering Student","datePosted":"2026-08-10T12:00:00Z",
        "hiringOrganization":{{"name":"Example Carbon Technologies"}},
        "jobLocation":[{{"address":{{"addressLocality":"Calgary","addressRegion":"Alberta",
        "addressCountry":"Canada"}}}}],"identifier":{{"value":"{job_id}"}},
        "directApply":true,"url":"{url}"}}</script></html>"""
        jobs = deel.fetch_jobs(
            Session([
                Response(listing, url="https://jobs.deel.test/example-carbon"),
                Response(detail, url=url),
            ]),
            deel_target(),
        )
        self.assertEqual(jobs[0].job_id, f"deel:example-carbon:{job_id}")
        self.assertEqual(jobs[0].location, "Calgary, Alberta, Canada")
        self.assertEqual(jobs[0].updated_at, "2026-08-10")
        self.assertEqual(jobs[0].url, url)

    def test_deel_exact_empty_itemlist_is_valid_zero_job_contract(self):
        body = """<html><script type="application/ld+json">{"@type":"Organization",
        "name":"Example Carbon Technologies","url":"https://jobs.deel.test/example-carbon"}</script>
        <script type="application/ld+json">{"@type":"ItemList","itemListElement":[]}</script></html>"""
        session = Session([Response(body, url="https://jobs.deel.test/example-carbon")])
        self.assertEqual(deel.fetch_jobs(session, deel_target()), [])
        self.assertTrue(session.deel_pagination["zero_job_contract"])

    def test_deel_transient_detail_failure_protects_inventory_without_placeholder(self):
        job_id = "21faddcf-7ad7-43f3-83b6-8a5615416aa2"
        url = f"https://jobs.deel.test/example-carbon/job-details/{job_id}/overview"
        listing = f"""<html><script type="application/ld+json">{{"@type":"Organization",
        "name":"Example Carbon Technologies","url":"https://jobs.deel.test/example-carbon"}}</script>
        <script type="application/ld+json">{{"@type":"ItemList","itemListElement":[{{"@type":"ListItem",
        "position":1,"url":"{url}"}}]}}</script></html>"""
        result = deel.fetch_jobs(
            Session(
                [
                    Response(listing, url="https://jobs.deel.test/example-carbon"),
                    requests.Timeout("detail timed out"),
                    requests.Timeout("detail timed out"),
                ]
            ),
            deel_target(),
        )

        self.assertEqual(result.jobs, [])
        self.assertEqual(
            result.inventory_items[0].item_id,
            f"deel:example-carbon:{job_id}",
        )
        self.assertEqual(result.item_failures[0].outcome, "unreadable")
        self.assertTrue(result.item_failures[0].retryable)
        self.assertTrue(result.scan["scan_complete"])

    def test_identity_challenge_session_and_bounds_fail_closed(self):
        wrong_identity = "<html><title>Other Company</title><ul id='jobs_list_container'></ul></html>"
        with self.assertRaises(AdapterError):
            teamtailor.fetch_jobs(Session([Response(wrong_identity)]), teamtailor_target())
        challenge = "<html><title>Access denied</title>Cloudflare challenge CAPTCHA</html>"
        with self.assertRaisesRegex(AdapterError, "blocked"):
            talentbrew.fetch_jobs(Session([Response(challenge, url=talentbrew_target().listing_url)]), talentbrew_target())
        with self.assertRaisesRegex(AdapterError, "page limit"):
            teamtailor.validate_target(teamtailor_target(max_pages=3))
        with self.assertRaisesRegex(AdapterError, "exact configured tenant"):
            deel.validate_target(deel_target(listing_url="https://jobs.deel.test/other"))


if __name__ == "__main__":
    unittest.main()
