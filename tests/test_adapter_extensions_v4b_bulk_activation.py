from __future__ import annotations

import unittest


from src.scraper.company_careers import scanner
from src.scraper.company_careers.adapters import lever, static_html
from src.scraper.company_careers.models import AdapterError, CompanyTarget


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


def lever_entry(**overrides):
    value = {
        "name": "Example", "platform": "lever", "slug": "example",
        "careers_url": "https://example.test/careers", "search_url": "https://jobs.lever.co/example",
        "endpoint_variant": "postings_api_v0", "allowed_apply_hosts": ["jobs.lever.co"],
        "max_pages": 1, "max_jobs": 20, "max_response_bytes": 3_000_000,
    }
    value.update(overrides)
    return value


class AdapterExtensionsV4BContractTests(unittest.TestCase):
    def test_21_production_parser_and_dispatch_usage(self):
        self.assertIs(scanner.ADAPTERS["lever"], lever.fetch_jobs)
        self.assertIs(scanner.ADAPTERS["static_html"], static_html.fetch_jobs)


    def test_23_unsupported_variants_fail_closed(self):
        with self.assertRaisesRegex(AdapterError, "unsupported variant"):
            lever.validate_target(CompanyTarget.from_dict(lever_entry(endpoint_variant="future_v9")))
        with self.assertRaisesRegex(AdapterError, "unsupported variant"):
            static_html.validate_target(CompanyTarget.from_dict(static_entry(endpoint_variant="future_shell")))


if __name__ == "__main__":
    unittest.main()
