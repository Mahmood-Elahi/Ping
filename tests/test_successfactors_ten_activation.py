"""SuccessFactors profile identity and fail-closed runtime fixtures."""
from functools import lru_cache

import pytest

from scripts import validate_source_integrity_canaries as canary
from dataclasses import replace
from src.scraper.company_careers.adapters import sap_successfactors as sf

from src.scraper.company_careers.adapters import successfactors_recovery_routing as routing
from src.scraper.company_careers.models import AdapterError
from src.scraper.company_careers.registry import load_target_companies
from tests.successfactors_activation_fixtures import REVIEWED, SnapshotSession



@lru_cache(maxsize=1)
def targets():
    return {t.name:t for t in load_target_companies(apply_reliability_repairs=True)}

@pytest.fixture(autouse=True)
def no_delays(monkeypatch):
    monkeypatch.setattr(sf.time,'sleep',lambda *_:None)


@pytest.mark.parametrize('name',REVIEWED)
@pytest.mark.parametrize('scenario',['success','zero','pagination','premature_short','missing_total','zero_missing_total',
                                    'duplicates','conflicting_id','repeated_page','malformed','foreign_apply',
                                    'missing_next','bad_next','timeout','mutation_once','second_mutation','identity'])
def test_ten_exact_runtime_inventory_and_absence_gates(name,scenario,monkeypatch):
    target=targets()[name]
    session=SnapshotSession(name,scenario)
    monkeypatch.setattr(canary,'BoundedSession',lambda *a,**kw:session)
    result=canary.run_canary(target,40)
    passed=scenario in {'success','zero','pagination','mutation_once'}
    assert (result['canary_outcome']=='PASS_COMPLETE') is passed,(name,scenario,result)
    assert result['authoritative_for_absence'] is passed
    if passed:
        expected={'success':3,'zero':0,'pagination':26,'mutation_once':26}[scenario]
        assert result['jobs_collected']==result['inventory_items_collected']==result['total_available']==expected
        assert result['source_identity_status']=='validated' and result['terminal_evidence_valid'] is True
    if scenario=='bad_next':assert len(session.calls)==1
    assert all('locale' not in url for url in session.calls)
    assert result['persistence_mode']=='none'


@pytest.mark.parametrize('name',REVIEWED)
def test_physical_canary_bound_never_becomes_terminal(name,monkeypatch):
    class BoundedSnapshot(SnapshotSession):
        def get(self,url,**kwargs):
            if self.requests_started>=1:raise canary.CanaryBudgetReached('fixture physical request cap')
            return super().get(url,**kwargs)
    session=BoundedSnapshot(name,'pagination');target=targets()[name]
    monkeypatch.setattr(canary,'BoundedSession',lambda *a,**kw:session)
    row=canary.run_canary(target,1)
    assert row['canary_outcome']!='PASS_COMPLETE' and row['requests_started']==1
    assert not row['scan_complete'] and not row['authoritative_for_absence']


@pytest.mark.parametrize('name',REVIEWED)
@pytest.mark.parametrize('field,value',[('identity_regex','.*'),('source_scope','other'),('allowed_apply_hosts',['evil.example']),
                                     ('search_url','https://evil.example/search/'),('inventory_authority','discovery_only')])
def test_exact_profile_alteration_never_falls_back_or_sends_request(name,field,value):
    target=replace(targets()[name], **{field: value});session=SnapshotSession(name,'zero')
    with pytest.raises(AdapterError,match='profile identity'):sf.fetch_jobs(session,target)
    assert session.requests_started==0


@pytest.mark.parametrize('alias',[' KEYENCE ','Ｋｅｙｅｎｃｅ','Keyence\u00a0'])
def test_canonical_alias_does_not_bypass_exact_contract(alias):
    target = replace(targets()['Keyence'])
    target.name = alias
    with pytest.raises(AdapterError,match='profile identity'):routing.mode(target)
