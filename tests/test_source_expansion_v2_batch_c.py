from __future__ import annotations

import unittest


from src.scraper.company_careers.adapters import clearcompany
from src.scraper.company_careers.models import AdapterError, CompanyTarget


class SourceExpansionV2BatchCContractTests(unittest.TestCase):
    def test_21_clearcompany_requires_exact_structured_brand(self):
        target = CompanyTarget(
            name="Firefly Aerospace", platform="clearcompany",
            careers_url="https://fireflyspace.com/careers/",
            site_id="00ed92c3-5bfb-7bfb-456d-4d9d77fef9a5",
        )
        item = {
            "id": "1d6af9b0-2438-4d2b-3038-45bdfbc711a1",
            "positionTitle": "Engineer", "brandName": "Firefly Aerospace",
            "applyLink": (
                "https://firefly.clearcompany.com/careers/jobs/"
                "1d6af9b0-2438-4d2b-3038-45bdfbc711a1/apply"
            ),
        }
        normalized = clearcompany._normalize(item, target)
        self.assertEqual(normalized.job_id, item["id"])
        item["brandName"] = "Different Company"
        with self.assertRaisesRegex(AdapterError, "mixed or ambiguous"):
            clearcompany._normalize(item, target)


if __name__ == "__main__":
    unittest.main()
