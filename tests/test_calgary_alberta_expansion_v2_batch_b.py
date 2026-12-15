from __future__ import annotations

import unittest

from pathlib import Path

import yaml


from src.scraper.company_careers.adapters import bamboohr
from src.scraper.company_careers.models import CompanyTarget


class CalgaryAlbertaExpansionV2BatchBContractTests(unittest.TestCase):
    def test_16_bamboohr_falls_back_to_the_exact_public_location_object(self):
        target = CompanyTarget.from_dict(
            next(item for item in yaml.safe_load(Path("config/target_companies.yaml").read_text())["target_companies"] if item["name"] == "Circle Cardiovascular Imaging")
        )
        contract = {
            "slug": "circlecardiovascularimaging",
            "careers_url": "https://circlecardiovascularimaging.bamboohr.com/careers",
        }
        job = bamboohr._normalize(
            {"atsLocation": {}},
            {
                "jobOpeningName": "Software Developer",
                "atsLocation": {},
                "location": {
                    "city": "Calgary",
                    "state": "Alberta",
                    "addressCountry": "Canada",
                },
            },
            target,
            contract,
            "215",
        )
        self.assertEqual(job.location, "Calgary, Alberta, Canada")
        self.assertEqual(job.offices, ["Calgary, Alberta, Canada"])
        self.assertEqual(
            job.url,
            "https://circlecardiovascularimaging.bamboohr.com/careers/215",
        )


if __name__ == "__main__":
    unittest.main()
