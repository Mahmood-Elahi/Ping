"""Retained live applicability, isolation, and real adapter regressions; no network."""
from copy import deepcopy
from dataclasses import asdict, replace
import json
from pathlib import Path

import pytest
import requests
import yaml

from src.scraper.company_careers.registry import load_target_companies
from src.scraper.company_careers.adapters import sap_successfactors as sf
from src.scraper.company_careers.adapters.successfactors_table_recovery import is_reviewed
from src.scraper.company_careers.models import AdapterError, CompanyTarget
from tests.successfactors_activation_fixtures import SnapshotSession
from scripts import validate_source_integrity_canaries as canary


def test_lam_profile_is_exact_and_cannot_change_employer_or_scope():
    target=next(t for t in load_target_companies() if t.name == "Lam Research")
    assert is_reviewed(target)
    for changed in (replace(target,name='Other'),replace(target,source_scope='other'),replace(target,identity_regex='.*')):
        with pytest.raises(AdapterError): is_reviewed(changed)


def test_supported_runner_and_launch_before_credentials():
    text=(Path(__file__).resolve().parents[1]/'.github/workflows/hourly-job-radar.yml').read_text()
    assert 'runs-on: ubuntu-24.04' in text
    assert 'ubuntu-latest' not in text
    assert 'ubuntu-24.04-${{ runner.arch }}-playwright' in text
    assert text.index('Verify Chromium launches') < text.index('Prepare production credentials')
    assert 'page.set_content(' in text and 'page.goto(' not in text
    assert '17 */6 * * *' in text


@pytest.mark.parametrize('scenario', ['success','zero','pagination','duplicates','conflicting_id',
    'missing_total','zero_missing_total','repeated_page','malformed','foreign_apply','bad_next',
    'missing_next','premature_short','identity','mutation_once','second_mutation','timeout'])
def test_lam_real_adapter_finalization(scenario,monkeypatch):
    target=next(t for t in load_target_companies() if t.name == "Lam Research")
    session=SnapshotSession('Lam Research',scenario)
    monkeypatch.setattr(sf.time,'sleep',lambda *_:None)
    monkeypatch.setattr(canary,'BoundedSession',lambda *a,**k:session)
    row=canary.run_canary(target,40)
    passed=scenario in {'success','zero','pagination','mutation_once'}
    assert (row['canary_outcome']=='PASS_COMPLETE') is passed,row
    assert row['authoritative_for_absence'] is passed
    assert row['can_reconcile_absence'] is passed
    assert row['persistence_mode']=='none'
