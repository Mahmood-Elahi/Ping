import copy
import hashlib
import threading
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta, timezone
from unittest.mock import patch

import pytest

from scripts import update_student_dashboard as dashboard
from src.integrations import dashboard_sync_recovery as recovery
from src.integrations.supabase_job_store import SupabaseJobStore
from tests.test_supabase_job_store import FakeResponse, FakeSupabaseClient, FakeTable


START = datetime(2026, 12, 12, 12, tzinfo=timezone.utc)
OTHER_TIME = START + timedelta(hours=1)
IDENTITY = {"revision": "fixture", "configuration": "fixture"}
PUBLICATION = {"source_health": [], "companies": [], "statuses": {}, "coverage": {}}


class JournalClient(FakeSupabaseClient):
    def __init__(self):
        super().__init__()
        self.storage = {recovery.HEADER: [], recovery.CHUNKS: []}
        self.guard = threading.Lock()
        self.fail_scope = None
        self.fail_upload = False

    def table(self, name):
        if name in self.storage or name == "scan_source_syncs":
            return JournalQuery(self, name)
        return super().table(name)

    def _finalize_sync(self, params):
        session = self.sync_sessions[params["p_sync_id"]]
        if session["p_company"] == self.fail_scope:
            raise RuntimeError("simulated finalizer cancellation")
        return super()._finalize_sync(params)

    def _begin_sync(self, params):
        if params["p_scan_id"] in {row["scan_id"] for row in self.storage[recovery.HEADER]}:
            assert any(row["status"] == "pending" for row in self.storage[recovery.HEADER])
        return super()._begin_sync(params)


class JournalQuery(FakeTable):
    def insert(self, row):
        self.new_row = copy.deepcopy(row)
        return self

    def neq(self, field, value):
        self.filters.append((field + "__neq", value))
        return self

    def or_(self, clause):
        self.lease_cutoff = datetime.fromisoformat(clause.split(",lease_until.lt.")[1])
        return self

    def execute(self):
        with self.client.guard:
            if self.name == "scan_source_syncs":
                rows = [{"scan_id": scan, "company": company, "source_scope": scope, "result": result}
                        for (scan, company, scope), result in self.client.source_syncs.items()]
            else:
                rows = self.client.storage[self.name]
            if hasattr(self, "new_row"):
                if self.name == recovery.HEADER:
                    if any(row["status"] != "complete" for row in rows):
                        raise RuntimeError("duplicate active header")
                    self.new_row.update(status="uploading", created_at=START.isoformat())
                if self.name == recovery.CHUNKS and self.client.fail_upload:
                    raise RuntimeError("private upload failure")
                rows.append(self.new_row)
                return FakeResponse([self.new_row])
            result = []
            for row in rows:
                if not all(row.get(field) == value if not field.endswith("__neq")
                           else row.get(field[:-5]) != value for field, value in self.filters):
                    continue
                if hasattr(self, "lease_cutoff") and row["lease_until"] and (
                    datetime.fromisoformat(row["lease_until"]) >= self.lease_cutoff
                ):
                    continue
                if self.updated_values is not None:
                    row.update(self.updated_values)
                    if row.get("status") == "complete":
                        source_chunks = self.client.storage[recovery.CHUNKS]
                        source_chunks[:] = [chunk for chunk in source_chunks if chunk["scan_id"] != row["scan_id"]]
                result.append(copy.deepcopy(row))
            for field, desc in reversed(self.orderings):
                result.sort(key=lambda row: row[field], reverse=desc)
            if self.row_range:
                lo, hi = self.row_range
                result = result[lo:hi + 1]
            return FakeResponse(result[:self.row_limit])


def store(client, now):
    return SupabaseJobStore(client, now_factory=lambda: now, sync_max_attempts=1)


def synchronize(store, *, started_at=START, freeze=None, jobs=(), companies=("A", "B")):
    return store.sync_student_jobs(
        jobs, successful_companies=companies, started_at=started_at,
        companies_checked=2, jobs_fetched=len(jobs), freeze=freeze,
    )


def snapshot(plan):
    return {"format_version": recovery.FORMAT_VERSION,
            "stage_schema_version": recovery.STAGE_SCHEMA_VERSION, "identity": IDENTITY,
            "plan": plan, "publication": PUBLICATION}


def freeze(journal, captured):
    def callback(plan):
        captured.update(snapshot(plan))
        journal.freeze(captured, workflow_run="100")
    return callback


def posting(company):
    return {"company": company, "source": "workday", "job_id": company,
            "title": "Engineering Intern", "apply_url": f"https://example.invalid/{company}"}


def test_interrupted_sync_restages_failed_scope_and_skips_receipts():
    client = JournalClient()
    journal = recovery.DashboardSyncRecovery(client, now=lambda: START)
    captured = {}
    synchronize(store(client, START - timedelta(hours=1)), started_at=START - timedelta(hours=1),
                jobs=[posting("A"), posting("B")])
    client.rpc_calls.clear()
    client.fail_scope = "B"
    with pytest.raises(RuntimeError, match="source synchronization finalize"):
        synchronize(store(client, START), freeze=freeze(journal, captured))

    plan = captured["plan"]
    scan_id = plan["scan_id"]
    assert (scan_id, "A", "default") in client.source_syncs
    assert (scan_id, "B", "default") not in client.source_syncs
    assert any(name == "abort_student_job_source_sync" for name, _ in client.rpc_calls)
    assert sorted(row["missing_successful_runs"] for row in client.scope_ownership.values()) == [0, 1]
    with pytest.raises(recovery.SyncRecoveryError, match="Another writer"):
        recovery.DashboardSyncRecovery(client, now=lambda: OTHER_TIME).load(scan_id, identity=IDENTITY)
    # Simulate an abruptly killed process. No finally handler released its lease.
    restart = recovery.DashboardSyncRecovery(client, now=lambda: START + timedelta(minutes=76))
    restored = restart.load(scan_id, identity=IDENTITY)
    assert restored == captured
    client.fail_scope = None
    client.rpc_calls.clear()
    retry = store(client, OTHER_TIME)
    result = retry.execute_sync_plan(restored["plan"], reconcile_receipts=True)
    assert result.missing_incremented == 2 and result.closed == 0
    assert [params["p_company"] for name, params in client.rpc_calls
            if name == "begin_student_job_source_sync"] == ["B"]
    assert sorted(row["missing_successful_runs"] for row in client.scope_ownership.values()) == [1, 1]
    assert all(row["status"] == "active" for row in client.tracked_jobs.values())

    client.rpc_calls.clear()
    assert retry.execute_sync_plan(restored["plan"], reconcile_receipts=True) == result
    assert client.rpc_calls == []
    restart.complete(scan_id)
    assert client.storage[recovery.CHUNKS] == []
    with pytest.raises(recovery.SyncRecoveryError, match="No sealed"):
        restart.load(scan_id, identity=IDENTITY)
    restart.ensure_idle()


def test_concurrent_restarts_only_one_claims():
    client = JournalClient()
    original = recovery.DashboardSyncRecovery(client, now=lambda: START)
    captured = {}
    synchronize(store(client, START), freeze=freeze(original, captured))
    scan_id = captured["plan"]["scan_id"]
    original.release(scan_id)

    def attempt():
        try:
            recovery.DashboardSyncRecovery(client, now=lambda: OTHER_TIME).load(scan_id, identity=IDENTITY)
            return True
        except recovery.SyncRecoveryError:
            return False

    with ThreadPoolExecutor(2) as pool:
        assert sorted(pool.map(lambda _: attempt(), range(2))) == [False, True]


@pytest.mark.parametrize("damage, message", [
    ("missing", "missing chunks"),
    ("bytes", "checksum mismatch"),
    ("base64", "Invalid frozen synchronization chunk"),
    ("header_version", "header version"),
    ("format_version", "input version"),
    ("stage_schema_version", "input version"),
    ("boolean_format_version", "input version"),
    ("configuration", "configuration or revision"),
    ("expired", "outside the replay window"),
    ("malformed_gzip", "Invalid frozen synchronization inputs"),
])
def test_bad_inputs_fail_before_source_rpcs(damage, message):
    client = JournalClient()
    original = recovery.DashboardSyncRecovery(client, now=lambda: START)
    captured = {}
    synchronize(store(client, START), freeze=freeze(original, captured))
    scan_id = captured["plan"]["scan_id"]
    original.release(scan_id)
    header, = client.storage[recovery.HEADER]
    chunk, = client.storage[recovery.CHUNKS]
    identity = IDENTITY
    from base64 import b64encode
    if damage == "missing":
        client.storage[recovery.CHUNKS].clear()
    elif damage == "bytes":
        chunk["payload"] = b64encode(b"changed").decode()
    elif damage == "base64":
        chunk["payload"] = "!!!!"
    elif damage == "header_version":
        header["format_version"] = 9
    elif damage in {"format_version", "stage_schema_version", "boolean_format_version", "malformed_gzip"}:
        if damage == "boolean_format_version":
            captured["format_version"] = True
        else:
            captured[damage] = 9
        digest, data = recovery.encode_snapshot(captured)
        if damage == "malformed_gzip":
            data = b"invalid gzip"
            digest = hashlib.sha256(data).hexdigest()
        chunk["payload"] = b64encode(data).decode()
        header["payload_sha256"] = digest
    elif damage == "configuration":
        identity = {}
    now = START + recovery.RESUME_WINDOW if damage == "expired" else OTHER_TIME
    client.rpc_calls.clear()
    with pytest.raises(recovery.SyncRecoveryError, match=message):
        recovery.DashboardSyncRecovery(client, now=lambda: now).load(scan_id, identity=identity)
    assert client.rpc_calls == [] and header["writer_token"] is None


def test_partial_freeze_cannot_write_or_resume():
    client = JournalClient()
    client.fail_upload = True
    original = recovery.DashboardSyncRecovery(client, now=lambda: START)
    with pytest.raises(recovery.SyncRecoveryError, match="journal operation"):
        synchronize(store(client, START), freeze=freeze(original, {}))
    header, = client.storage[recovery.HEADER]
    assert header["status"] == "uploading" and not client.rpc_calls
    with pytest.raises(recovery.SyncRecoveryError, match="requires recovery"):
        original.ensure_idle()
    with pytest.raises(recovery.SyncRecoveryError, match="No sealed"):
        original.load(header["scan_id"], identity=IDENTITY)


def test_recovery_rejects_configured_secrets_without_echoing_them(monkeypatch):
    credential = "test-key-present-in-input"
    monkeypatch.setenv("SUPABASE_SERVICE_ROLE_KEY", credential)
    with pytest.raises(recovery.SyncRecoveryError, match="Configured credentials") as error:
        recovery.encode_snapshot({"field": credential})
    assert credential not in str(error.value)


def test_dashboard_resume_does_not_construct_acquisition(monkeypatch):
    client = JournalClient()
    original = recovery.DashboardSyncRecovery(client, now=lambda: START)
    captured = {}
    synchronize(store(client, START), freeze=freeze(original, captured))
    scan_id = captured["plan"]["scan_id"]
    original.release(scan_id)
    resumed_store = store(client, OTHER_TIME)
    monkeypatch.setattr(resumed_store, "validate_setup", lambda: None)
    with (
        patch.object(dashboard, "_recovery_identity", return_value=IDENTITY),
        patch.object(dashboard, "DashboardSyncRecovery", return_value=
                     recovery.DashboardSyncRecovery(client, now=lambda: OTHER_TIME)),
        patch.object(dashboard.SupabaseJobStore, "from_env", return_value=resumed_store),
        patch.object(dashboard, "build_pipeline") as build_pipeline,
        patch.object(dashboard, "_initialize_publisher", return_value=None),
    ):
        assert dashboard.main(["--resume-sync", scan_id, "--skip-sheets", "--no-freshness"]) == 0
        build_pipeline.assert_not_called()
    assert client.storage[recovery.HEADER][0]["status"] == "complete"
    assert client.scan_runs[-1]["diagnostics"]["publication_status"] == "skipped"


def test_chunk_write_failure_aborts_then_restages_frozen_positive_rows():
    client = JournalClient()
    initial = recovery.DashboardSyncRecovery(client, now=lambda: START)
    captured = {}
    with patch.object(client, "_stage_chunk", side_effect=RuntimeError("fixture staging transport failure")):
        with pytest.raises(RuntimeError, match="source synchronization staging"):
            synchronize(store(client, START), jobs=[posting("A")], freeze=freeze(initial, captured))
    scan_id = captured["plan"]["scan_id"]
    assert not client.source_syncs and not client.tracked_jobs and not client.sync_stage
    initial.release(scan_id)
    journal = recovery.DashboardSyncRecovery(client, now=lambda: OTHER_TIME)
    restored = journal.load(scan_id, identity=IDENTITY)
    assert store(client, OTHER_TIME).execute_sync_plan(restored["plan"], reconcile_receipts=True).inserted == 1
    assert len(client.source_syncs) == 2
    journal.complete(scan_id)


def test_terminated_process_reuses_same_staged_session_and_exact_chunks():
    client = JournalClient()
    first = recovery.DashboardSyncRecovery(client, now=lambda: START)
    captured = {}
    with patch.object(client, "_finalize_sync", side_effect=KeyboardInterrupt):
        with pytest.raises(KeyboardInterrupt):
            synchronize(store(client, START), jobs=[posting("A")], freeze=freeze(first, captured))
    scan_id = captured["plan"]["scan_id"]
    session_id, = client.sync_stage
    assert client.sync_stage[session_id] and not client.source_syncs
    assert not any(name == "abort_student_job_source_sync" for name, _ in client.rpc_calls)

    restart = recovery.DashboardSyncRecovery(client, now=lambda: START + timedelta(minutes=76))
    restored = restart.load(scan_id, identity=IDENTITY)
    with pytest.raises(ValueError, match="chunk settings differ"):
        SupabaseJobStore(client, sync_chunk_rows=100).execute_sync_plan(
            restored["plan"], reconcile_receipts=True,
        )
    client.rpc_calls.clear()
    assert store(client, OTHER_TIME).execute_sync_plan(
        restored["plan"], reconcile_receipts=True,
    ).inserted == 1
    assert [params["p_sync_id"] for name, params in client.rpc_calls
            if name == "begin_student_job_source_sync" and params["p_company"] == "A"] == [session_id]
    assert not any(client.sync_stage.values())
    restart.complete(scan_id)


def test_blank_title_cannot_leave_an_unsealed_journal():
    client = JournalClient()
    journal = recovery.DashboardSyncRecovery(client, now=lambda: START)
    with pytest.raises(recovery.SyncRecoveryError, match="Invalid frozen"):
        synchronize(store(client, START), jobs=[dict(posting("A"), title=" ")],
                    freeze=freeze(journal, {}))
    assert not client.storage[recovery.HEADER] and not client.storage[recovery.CHUNKS]
    assert not client.rpc_calls
    journal.ensure_idle()


def test_empty_workday_title_is_contained_before_sync(monkeypatch):
    from src.scraper.company_careers.scanner import CompanyCareersScanner
    from tests import test_phase4_workday_protocol as protocol

    original = protocol.item
    monkeypatch.setattr(protocol, "item", lambda i: dict(original(i), title=" ") if i else original(i))
    report = CompanyCareersScanner(
        targets=[protocol.target()], session=protocol.DatasetSession(2),
    ).scan()
    result, = report.results
    assert not result.authoritative_for_absence
    assert result.scan_health == "failed"
    assert not report.normalized_jobs and not report.jobs
