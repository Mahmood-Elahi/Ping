from __future__ import annotations

import unittest

from pathlib import Path

import yaml


from src.scraper.company_careers.adapters import adp
from src.scraper.company_careers.models import AdapterError, CompanyTarget


class OntarioCanadaExpansionV1BatchBContractTests(unittest.TestCase):
    def test_14_adp_workforce_now_allows_only_reviewed_english_locales(self):
        vector = next(item for item in yaml.safe_load(Path("config/target_companies.yaml").read_text())["target_companies"] if item["name"] == "Vector Institute")
        adp.validate_target(CompanyTarget.from_dict(vector))
        invalid = dict(vector)
        invalid["careers_url"] = invalid["careers_url"].replace("en_CA", "fr_CA")
        with self.assertRaisesRegex(AdapterError, "language is invalid"):
            adp.validate_target(CompanyTarget.from_dict(invalid))


if __name__ == "__main__":
    unittest.main()
