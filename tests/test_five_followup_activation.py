from dataclasses import replace

import pytest

from src.scraper.company_careers.adapters import smartrecruiters
from src.scraper.company_careers.models import AdapterError
from src.scraper.company_careers.registry import load_target_companies




def test_bosch_bounds_stay_tied_to_exact_scope_and_listing_mode():
    target=next(t for t in load_target_companies(apply_reliability_repairs=True) if t.name=="Bosch")
    smartrecruiters.validate_target(target)
    for changed in (replace(target,name="Other"),replace(target,source_scope="student"),replace(target,max_jobs=6501),
                    replace(target,selective_detail_enrichment=True)):
        with pytest.raises(AdapterError):
            smartrecruiters.validate_target(changed)
