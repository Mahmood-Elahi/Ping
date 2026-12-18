"""Offline acquisition through the actual dashboard transport and output boundary."""
from datetime import timedelta
import json

import pytest
import requests

from scripts import update_student_dashboard as dashboard
from scripts.acquisition_receipts import AcquisitionReceipts
from scripts.public_ci_report import PublicCIReporter
from src.scraper.company_careers import scanner
from src.scraper.company_careers.models import CompanyTarget
from src.scraper.company_careers.source_cooldown import source_health_key
from src.scraper.company_careers.workday_telemetry import WorkdayTelemetry
from src.scraper.company_careers.workday_throttle import WorkdayThrottle
from tests.test_update_student_dashboard import FakeStore
from tests.test_workday_telemetry import AS_OF, fake_response, workday_target


def read(path):
    raw = path.read_text()
    assert all(text not in raw for text in ("https:", "PRIVATE", "myworkdayjobs", "Bearer"))
    records = list(map(json.loads, raw.splitlines()))
    assert [r["seq"] for r in records] == list(range(1, len(records) + 1))
    return records


def test_failure_after_scan_preserves_requests_authority_and_stage(monkeypatch, tmp_path):
    path = tmp_path / "receipt"
    report = tmp_path / "legacy"
    report.touch()
    monkeypatch.setenv("PING_ACQUISITION_RECEIPTS", str(path))
    monkeypatch.setenv("PING_PUBLIC_REPORT_PATH", str(report))
    store = FakeStore(sync_error=RuntimeError("PRIVATE"))
    monkeypatch.setattr(dashboard.SupabaseJobStore, "from_env", lambda **_: store)
    current = workday_target("test")
    held = workday_target("held")
    store.source_health_rows[source_health_key(held)] = {
        "cooldown_until": (AS_OF + timedelta(hours=1)).isoformat(),
    }
    other = CompanyTarget(name="PRIVATE", platform="fixture")
    monkeypatch.setattr(dashboard, "load_target_companies", lambda **_: [current, held, other])

    def fixture(session, *_):
        session.get("https://example.invalid/PRIVATE")
        raise requests.Timeout("Bearer PRIVATE")

    def dispatch(_, request, **kwargs):
        response = fake_response(request, 200)
        if request.url.endswith("PRIVATE"):
            response.status_code = 302
            response.headers["Location"] = "/redirect"
            response.headers["Retry-After"] = "PRIVATE"
            response.request = request
        return response

    monkeypatch.setitem(scanner.ADAPTERS, "fixture", fixture)
    monkeypatch.setattr(requests.adapters.HTTPAdapter, "send", dispatch)
    args = dashboard.parse_args(["--skip-sheets", "--no-freshness", "--as-of", AS_OF.isoformat()])
    args.candidate_profile = None
    with pytest.raises(RuntimeError, match="PRIVATE"):
        dashboard.run_update(args)
    records = read(path)
    assert len([r for r in records if r["event"] == "configured"]) == 3
    holds = [r for r in records if r["event"] == "cooldown"]
    assert [r["present"] for r in holds] == [False, True, False]
    assert holds[1]["until"] == (AS_OF + timedelta(hours=1)).isoformat()
    redirect, = [r for r in records if r["event"] == "response" and r["status"] == 302]
    assert redirect["retry_after"] and len(redirect["host_sha256"]) == 64
    assert "example.invalid" not in path.read_text()
    results = {r["source"]: r for r in records if r["event"] == "terminal"}
    assert results[1]["absence"] and results[1]["requests"] == results[1]["listing_posts"] == 1
    assert not results[2]["invoked"] and results[2]["requests"] == 0 and results[2]["deferral"]
    assert results[3]["requests"] == 2 and results[3]["reason"] == "timeout"
    assert results[2]["authority"] == results[3]["authority"] == "incomplete"
    assert not results[3]["absence"]
    stages = {r["data"]["stage"]: r["data"]["status"] for r in records
              if r["event"] == "public" and r["data"]["type"] == "stage"}
    assert stages["company_scanning"] == "succeeded"
    assert stages["supabase_synchronization"] == "failed"
    assert "google_sheets_publication" not in stages


def test_interruption_records_invocation_and_inflight_dispatch(monkeypatch, tmp_path):
    targets = [workday_target(name) for name in ("first", "next")]
    journal = AcquisitionReceipts(tmp_path / "journal")
    journal.start(targets, False)
    telemetry = WorkdayTelemetry(PublicCIReporter(None).emit, journal.observe)

    def interrupt(*args, **kwargs):
        raise KeyboardInterrupt

    monkeypatch.setattr(requests.adapters.HTTPAdapter, "send", interrupt)
    with pytest.raises(KeyboardInterrupt):
        scanner.CompanyCareersScanner(
            targets=targets, workday_telemetry=telemetry, max_workers=1,
            session_factory=WorkdayThrottle().session, parent_source_mappings=[],
        ).scan()
    records = read(journal.path)
    assert [r["event"] for r in records] == [
        "run", "configured", "configured", "plan", "plan", "invoke", "dispatch"
    ]
    assert records[-1]["source"] == 1


def test_every_roster_slot_reconciles_without_using_an_adapter_or_browser(tmp_path):
    targets = dashboard.configure_student_targets(dashboard.load_target_companies(apply_reliability_repairs=True))
    journal = AcquisitionReceipts(tmp_path / "journal")
    journal.start(targets, False)
    telemetry = WorkdayTelemetry(None, journal.observe)
    # Exercise the full physical roster as synthetic stored skips only.
    states = {source_health_key(t): {"cooldown_until": (AS_OF + timedelta(days=1)).isoformat()}
              for t in targets}
    current = scanner.CompanyCareersScanner(
        targets=targets, workday_telemetry=telemetry, as_of=AS_OF, cooldown_states=states,
        session_factory=lambda: pytest.fail("unexpected session"), parent_source_mappings=[],
    )
    current._scan()
    records = read(journal.path)
    for kind in ("configured", "plan", "terminal"):
        assert sorted(r["source"] for r in records if r["event"] == kind) == list(range(1, len(targets)+1))
    assert len({r["key_sha256"] for r in records if r["event"] == "configured"}) == len(targets)
    assert all(r["requests"] == 0 and not r["absence"] and not r["invoked"]
               for r in records if r["event"] == "terminal")


def test_profile_failure_has_roster_and_no_acquisition(monkeypatch, tmp_path):
    path = tmp_path / "receipt"
    monkeypatch.setenv("PING_ACQUISITION_RECEIPTS", str(path))
    monkeypatch.setenv("PING_WORKDAY_ADAPTIVE_SCHEDULER", "true")
    monkeypatch.delenv("PING_WORKDAY_REVIEWED_PROFILE", raising=False)
    monkeypatch.setattr(dashboard, "load_target_companies", lambda **_: [workday_target("one")])
    with pytest.raises(ValueError, match="reviewed telemetry"):
        dashboard.run_update(dashboard.parse_args([]))
    records = read(path)
    assert [r["event"] for r in records] == ["run", "configured", "public"]
    assert records[-1]["data"]["status"] == "failed"
