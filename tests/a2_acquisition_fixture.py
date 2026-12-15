"""Fixed scanner-to-persistence replay for A2. All I/O boundaries are fakes."""

from datetime import timedelta
from itertools import count
import json
import sys
from pathlib import Path
from types import SimpleNamespace
from urllib.parse import urlsplit
from uuid import UUID

import pytest
import requests

from src.integrations import supabase_job_store
from src.scraper.company_careers import scanner
from src.scraper.company_careers.adapters import workday
from src.scraper.company_careers.models import CompanyScanResult, InventoryAuthority
from src.scraper.company_careers.source_cooldown import (
    classify_failure,
    cooldown_active,
    reconcile_source_health,
    source_health_key,
)
from src.scraper.company_careers.workday_telemetry import WorkdayTelemetry
from src.scraper.company_careers.workday_throttle import WorkdayThrottle
from tests.test_phase4_workday_protocol import item
from tests.test_workday_telemetry import AS_OF, fake_response, workday_target


def fixture_scan(monkeypatch, emit):
    names = ("complete", "discovery", "forbidden", "cooldown", "rate-limit", "host-hold",
             "second-limit", "backpressure", "overflow")
    targets = [
        workday_target(name, tenant="rate-limit" if name == "host-hold" else name)
        for name in names
    ]
    targets[1].inventory_authority = InventoryAuthority.DISCOVERY_ONLY
    keys = {target.name: source_health_key(target) for target in targets}
    expired = (AS_OF - timedelta(hours=1)).isoformat()
    prior = {
        "cooldown_until": expired,
        "consecutive_transient_failures": 5,
        "last_failure_classification": "transient_transport",
        "updated_at": expired,
        "last_successful_authoritative_inventory": expired,
    }
    states = {key: dict(prior) for key in keys.values()}
    states[keys["cooldown"]]["cooldown_until"] = (AS_OF + timedelta(hours=4)).isoformat()
    states[keys["overflow"]]["updated_at"] = AS_OF.isoformat()
    seconds = [0.0]
    invocations = []
    requests_sent = []

    def dispatch(_adapter, request, **kwargs):
        tenant = urlsplit(request.url).hostname.split(".")[0]
        status, header = {
            "complete": (200, None),
            "discovery": (200, None),
            "forbidden": (403, None),
            "rate-limit": (429, "90"),
            "second-limit": (429, "100000"),
        }[tenant]
        requests_sent.append({
            "method": request.method, "url": request.url, "body": request.body.decode(),
            "headers": dict(request.headers), "timeout": kwargs["timeout"],
            "status": status, "retry_after": header, "at": seconds[0],
        })
        seconds[0] += 0.25
        response = fake_response(request, status, retry_after=header)
        if status == 200:
            total = 21 if tenant == "complete" else 1
            offset = json.loads(request.body)["offset"]
            response._content = json.dumps({
                "total": total, "jobPostings": [item(i) for i in range(offset, min(offset + 20, total))],
                "facets": [],
            }).encode()
        return response

    def observed_adapter(session, target, timeout):
        invocations.append(target.name)
        return workday.fetch_jobs(session, target, timeout)

    monkeypatch.setattr(requests.adapters.HTTPAdapter, "send", dispatch)
    monkeypatch.setitem(scanner.ADAPTERS, "workday", observed_adapter)
    monkeypatch.setattr(scanner, "WORKDAY_RECOVERY_SOURCES_PER_SCAN", 7)
    throttle = WorkdayThrottle(
        clock=lambda: seconds[0],
        sleep=lambda delay: seconds.__setitem__(0, seconds[0] + delay),
        wall_clock=lambda: AS_OF.timestamp() + seconds[0],
    )
    telemetry = WorkdayTelemetry(emit)
    current = scanner.CompanyCareersScanner(
        targets=targets, parent_source_mappings=[], max_workers=1, session_factory=throttle.session,
        cooldown_states=states, as_of=AS_OF, workday_telemetry=telemetry,
    )
    plan = current._plan_workday_recovery()
    staged, overflow = plan.staged, plan.overflow
    initial_eligibility = {name: not cooldown_active(states[key], as_of=AS_OF) for name, key in keys.items()}
    report = current.scan()
    assert all(type(result) is CompanyScanResult for result in report.results)
    assert [result.target.name for result in report.results] == list(names)
    assert invocations == [name for name in names if name not in {"cooldown", "overflow"}]
    evidence = dict(
        requests=requests_sent, invocations=invocations, initial_states=states,
        recovery_order=[target.name for _, target in staged],
        overflow=[target.name for _, target in overflow], initial_eligibility=initial_eligibility,
        source_keys=keys,
    )
    return current, report, evidence


class RecordingStoreClient:
    def __init__(self):
        self.calls = []

    def table(self, name):
        self.table_name = name
        return self

    def upsert(self, payload, *, on_conflict):
        self.calls.append((self.table_name, on_conflict, payload))
        return self

    def rpc(self, name, payload):
        self.calls.append((name, payload))
        return self

    def execute(self):
        result = {"heartbeat_writes": 0} if len(self.calls[-1]) == 2 else []
        return SimpleNamespace(data=result)


def serialize(value):
    return (json.dumps(value, sort_keys=True, separators=(",", ":"), ensure_ascii=True,
                       allow_nan=False) + "\n").encode()


def capture(monkeypatch):
    scan, report, evidence = fixture_scan(monkeypatch, lambda _kind, **_fields: True)
    states = evidence["initial_states"]
    rows = reconcile_source_health(report.results, states, as_of=AS_OF)
    written = {row["company"]: row for row in rows}
    assert set(written) == {"complete", "discovery", "forbidden", "rate-limit", "host-hold", "second-limit"}
    assert written["host-hold"]["cooldown_until"] == (AS_OF + timedelta(seconds=94.25)).isoformat()
    assert written["host-hold"]["consecutive_transient_failures"] == 5
    assert written["rate-limit"]["consecutive_transient_failures"] == 6
    assert written["complete"]["consecutive_transient_failures"] == 0
    assert [result.target.name for result in report.results if result.authoritative_for_absence] == ["complete"]
    assert [request["status"] for request in evidence["requests"]] == [200, 200, 200, 403, 429, 429]
    client = RecordingStoreClient()
    ids = count(1)
    monkeypatch.setattr(supabase_job_store.uuid, "uuid4", lambda: UUID(int=next(ids)))
    monkeypatch.setattr(supabase_job_store, "time", SimpleNamespace(perf_counter=lambda: 0.0))
    store = supabase_job_store.SupabaseJobStore(client, now_factory=lambda: AS_OF)
    sync = store.sync_student_jobs(
        report.jobs, successful_companies=["complete"], started_at=AS_OF, companies_checked=len(report.results),
        jobs_fetched=sum(result.fetched_count for result in report.results),
        lifecycle_jobs=report.normalized_jobs, successful_source_scopes=report.authoritative_source_scopes(),
        protected_source_keys_by_scope=report.protected_source_keys_by_scope(),
    )
    store.persist_source_health(rows)
    table, conflict, payload = client.calls[-1]
    assert (table, conflict) == ("job_source_health", "source_key")
    evidence.update(
        sync_calls=client.calls[:-1], sync_outcome=vars(sync),
        coverage=[result.to_coverage_dict() for result in report.results],
        failure_classifications=[classify_failure(result) for result in report.results],
        authoritative_scopes=report.authoritative_source_scopes(),
        protected_by_scope=[
            [scope, sorted(keys)] for scope, keys in report.protected_source_keys_by_scope().items()
        ],
        cooldown_eligibility_after={
            result.target.name: not cooldown_active(
                written.get(result.target.name, states[evidence["source_keys"][result.target.name]]),
                as_of=AS_OF,
            )
            for result in report.results
        },
    )
    return serialize(payload), serialize(evidence)


if __name__ == "__main__":
    with pytest.MonkeyPatch.context() as monkeypatch:
        payload, evidence = capture(monkeypatch)
    path = Path(sys.argv[1])
    path.with_suffix(".health.json").write_bytes(payload)
    path.with_suffix(".operations.json").write_bytes(evidence)
