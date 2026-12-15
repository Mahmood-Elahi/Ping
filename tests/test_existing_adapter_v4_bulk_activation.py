from __future__ import annotations

import unittest


from src.scraper.company_careers.adapters import workday


class ExistingAdapterV4ContractTests(unittest.TestCase):
    def test_40_workday_uses_path_corroborated_requisition_field(self):
        self.assertEqual(
            workday._stable_job_id(
                ["Spotlight Job", "JR0281513"],
                "/job/US-Oregon-Hillsboro/Engineer_JR0281513",
            ),
            "JR0281513",
        )
        self.assertEqual(
            workday._stable_job_id(["JR1"], "/job/Dublin/Engineer_JR1"),
            "JR1",
        )


if __name__ == "__main__":
    unittest.main()
