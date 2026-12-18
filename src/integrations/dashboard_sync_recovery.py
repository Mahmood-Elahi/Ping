"""Private, versioned storage for the exact dashboard synchronization plan."""

from __future__ import annotations

import base64
import gzip
import hashlib
import io
import json
import re
import uuid
from datetime import datetime, timedelta, timezone
from typing import Any, Callable

from src.integrations.supabase_job_store import SYNC_SCAN_NAMESPACE, _configured_secrets, _json_safe
from src.scraper.company_careers.incremental import IncrementalCheckpoint, ResultAuthority
from src.utils.source_scope import normalize_source_scope, source_scope_key

FORMAT_VERSION = 1
STAGE_SCHEMA_VERSION = 1
# Keep the replay window shorter than the reviewed seven-day receipt retention.
RESUME_WINDOW = timedelta(days=4)
WRITER_LEASE = timedelta(minutes=75)
CHUNK_BYTES = 256 * 1024
MAX_CHUNKS = 256
MAX_JSON_BYTES = 512 * 1024 * 1024
HEADER = "dashboard_sync_recovery"
CHUNKS = "dashboard_sync_recovery_chunks"


class SyncRecoveryError(RuntimeError):
    """A bounded operational error that contains no provider or payload data."""


def _reject_credentials(encoded: bytes, additional_secrets: tuple[str, ...]) -> None:
    secrets = (*_configured_secrets(), *additional_secrets)
    if any(len(value) >= 8 and json.dumps(value, ensure_ascii=False)[1:-1].encode() in encoded
           for value in secrets):
        raise SyncRecoveryError("Configured credentials were detected in frozen synchronization inputs")
    if re.search(rb"-----BEGIN [A-Z ]*PRIVATE KEY-----", encoded):
        raise SyncRecoveryError("Private key material was detected in frozen synchronization inputs")


def encode_snapshot(snapshot: dict[str, Any], *, secrets: tuple[str, ...] = ()) -> tuple[str, bytes]:
    encoded = json.dumps(_json_safe(snapshot), ensure_ascii=False, allow_nan=False,
                         separators=(",", ":"), sort_keys=True).encode()
    _reject_credentials(encoded, secrets)
    if len(encoded) > MAX_JSON_BYTES:
        raise SyncRecoveryError("Frozen synchronization inputs exceed the JSON size limit")
    compressed = gzip.compress(encoded, compresslevel=3, mtime=0)
    if len(compressed) > CHUNK_BYTES * MAX_CHUNKS:
        raise SyncRecoveryError("Frozen synchronization inputs exceed the storage size limit")
    return hashlib.sha256(compressed).hexdigest(), compressed


def decode_snapshot(compressed: bytes, digest: str, *, scan_id: str,
                    identity: dict[str, Any]) -> dict[str, Any]:
    if len(compressed) > CHUNK_BYTES * MAX_CHUNKS or hashlib.sha256(compressed).hexdigest() != digest:
        raise SyncRecoveryError("Frozen synchronization input checksum mismatch")
    try:
        with gzip.GzipFile(fileobj=io.BytesIO(compressed)) as stream:
            encoded = stream.read(MAX_JSON_BYTES + 1)
        if len(encoded) > MAX_JSON_BYTES:
            raise ValueError("JSON size")
        snapshot = json.loads(encoded)
        if (type(snapshot["format_version"]) is not int
                or snapshot["format_version"] != FORMAT_VERSION
                or type(snapshot["stage_schema_version"]) is not int
                or snapshot["stage_schema_version"] != STAGE_SCHEMA_VERSION):
            raise SyncRecoveryError("Incompatible frozen synchronization input version")
        if snapshot["identity"] != identity:
            raise SyncRecoveryError("Frozen synchronization configuration or revision differs")
        plan = snapshot["plan"]
        scan = plan["scan"]
        if (plan["scan_id"] != scan_id
                or str(uuid.uuid5(SYNC_SCAN_NAMESPACE, scan["started_at"])) != scan_id
                or datetime.fromisoformat(scan["started_at"]).utcoffset() is None
                or datetime.fromisoformat(scan["completed_at"]).utcoffset() is None):
            raise ValueError("scan identity")
        if type(plan["close_after_missing_runs"]) is not int or plan["close_after_missing_runs"] < 1:
            raise ValueError("lifecycle threshold")
        if any(type(plan[key]) is not int or plan[key] < 1 for key in ("sync_chunk_rows", "sync_chunk_bytes")):
            raise ValueError("chunk bounds")
        counts = (plan["normalized_jobs"], plan["over_age_correction_rows"],
                  scan["companies_checked"], scan["jobs_fetched"], scan["jobs_retained"])
        if (type(plan["retention_managed"]) is not bool
                or not isinstance(plan["scopes"], list)
                or not isinstance(plan["source_summary"], dict)
                or not isinstance(scan["exclusion_counts"], dict)
                or any(type(value) is not int or value < 0 for value in counts)
                or (plan["scan_runtime_seconds"] is not None
                    and type(plan["scan_runtime_seconds"]) not in (float, int))
                or any(scan[key] is not None and not isinstance(scan[key], str)
                       for key in ("coverage_report_path", "ranked_artifact_path"))):
            raise ValueError("sync plan structure")
        identities = set()
        for scope in plan["scopes"]:
            company, name, key = scope["company"], scope["source_scope"], scope["source_scope_key"]
            if (not company or name != normalize_source_scope(name)
                    or key != source_scope_key(company, name) or key in identities):
                raise ValueError("scope identity")
            identities.add(key)
            if scope["authority"] is not None:
                ResultAuthority(scope["authority"])
            if not isinstance(scope["protected_source_keys"], list) or not all(
                isinstance(item, str) and item for item in scope["protected_source_keys"]
            ):
                raise ValueError("protected identities")
            if scope["checkpoint"] is not None:
                checkpoint = IncrementalCheckpoint.from_mapping(scope["checkpoint"])
                if checkpoint.source_scope_key != key:
                    raise ValueError("checkpoint scope")
            if not isinstance(scope["rows"], list):
                raise ValueError("staged rows")
            row_keys = set()
            for row in scope["rows"]:
                if (row["company"] != company or row["source_scope"] != name
                        or row["source_scope_key"] != key
                        or not all(isinstance(row[k], str) and row[k] for k in (
                            "source_key", "provider_source_key", "title", "source_platform",
                            "first_seen_at", "last_seen_at", "status", "lifecycle_status",
                        )) or row["source_key"] in row_keys):
                    raise ValueError("staged identity")
                row_keys.add(row["source_key"])
        publication = snapshot["publication"]
        if (not isinstance(publication["source_health"], list)
                or not isinstance(publication["companies"], list)
                or not isinstance(publication["statuses"], dict)
                or not isinstance(publication["coverage"], dict)):
            raise ValueError("publication structure")
    except SyncRecoveryError:
        raise
    except (KeyError, TypeError, ValueError, OverflowError, OSError, EOFError, RecursionError):
        raise SyncRecoveryError("Invalid frozen synchronization inputs") from None
    return snapshot


class DashboardSyncRecovery:
    """Write once, verify all bytes before use, and serialize recovery writers."""

    def __init__(self, client: Any, *, now: Callable[[], datetime] | None = None):
        self.client = client
        self.now = now or (lambda: datetime.now(timezone.utc))
        self.writer_token = str(uuid.uuid4())

    @staticmethod
    def _execute(query: Any) -> list[dict[str, Any]]:
        try:
            rows = query.execute().data
            if not isinstance(rows, list):
                raise ValueError("Invalid recovery response")
            return rows
        except Exception:
            raise SyncRecoveryError("Private synchronization journal operation failed") from None

    def ensure_idle(self) -> None:
        active = self._execute(
            self.client.table(HEADER).select("scan_id").neq("status", "complete").limit(1)
        )
        if active:
            raise SyncRecoveryError("A previous private synchronization journal requires recovery")

    def freeze(self, snapshot: dict[str, Any], *, workflow_run: str,
               secrets: tuple[str, ...] = ()) -> None:
        scan_id = snapshot["plan"]["scan_id"]
        digest, compressed = encode_snapshot(snapshot, secrets=secrets)
        # Reject invalid plans before acquiring the single active upload slot.
        decode_snapshot(compressed, digest, scan_id=scan_id, identity=snapshot["identity"])
        chunks = [compressed[offset:offset + CHUNK_BYTES]
                  for offset in range(0, len(compressed), CHUNK_BYTES)]
        if not re.fullmatch(r"[0-9]{1,20}", workflow_run):
            raise SyncRecoveryError("Private synchronization recovery requires the original workflow run ID")
        self._execute(self.client.table(HEADER).insert({
            "scan_id": scan_id,
            "format_version": FORMAT_VERSION,
            "payload_sha256": digest,
            "chunk_count": len(chunks),
            "original_workflow_run": workflow_run,
            "writer_token": self.writer_token,
            "lease_until": (self.now() + WRITER_LEASE).isoformat(),
        }))
        for index, payload in enumerate(chunks):
            self._execute(self.client.table(CHUNKS).insert({
                "scan_id": scan_id,
                "chunk_number": index,
                "payload": base64.b64encode(payload).decode("ascii"),
            }).select("chunk_number"))
        stored = self._load_chunks(scan_id, len(chunks))
        if stored != compressed:
            raise SyncRecoveryError("Frozen synchronization input checksum mismatch")
        self._transition(scan_id, "uploading", {"status": "pending"})

    def _load_chunks(self, scan_id: str, count: int) -> bytes:
        if type(count) is not int or not 1 <= count <= MAX_CHUNKS:
            raise SyncRecoveryError("Invalid frozen synchronization chunk count")
        chunks = []
        for offset in range(0, count, 8):
            rows = self._execute(
                self.client.table(CHUNKS).select("chunk_number,payload").eq("scan_id", scan_id)
                .order("chunk_number").range(offset, min(offset + 8, count) - 1)
            )
            try:
                for row in rows:
                    number = row["chunk_number"]
                    if number != len(chunks):
                        raise ValueError("Unexpected chunk")
                    chunk = base64.b64decode(row["payload"], validate=True)
                    if not chunk or len(chunk) > CHUNK_BYTES or (
                        number < count - 1 and len(chunk) != CHUNK_BYTES
                    ):
                        raise ValueError("Invalid chunk")
                    chunks.append(chunk)
            except (ValueError, KeyError, TypeError):
                raise SyncRecoveryError("Invalid frozen synchronization chunk") from None
        if len(chunks) != count:
            raise SyncRecoveryError("Frozen synchronization inputs are missing chunks")
        return b"".join(chunks)

    def load(self, scan_id: str, *, identity: dict[str, Any]) -> dict[str, Any]:
        rows = self._execute(
            self.client.table(HEADER).select(
                "status,format_version,payload_sha256,chunk_count,created_at"
            ).eq("scan_id", scan_id)
        )
        if len(rows) != 1 or rows[0]["status"] != "pending":
            raise SyncRecoveryError("No sealed pending inputs for this scan")
        header = rows[0]
        if header["format_version"] != FORMAT_VERSION:
            raise SyncRecoveryError("Incompatible synchronization journal header version")
        now = self.now()
        age = now - datetime.fromisoformat(header["created_at"])
        if not timedelta(0) <= age < RESUME_WINDOW:
            raise SyncRecoveryError("Frozen synchronization inputs are outside the replay window")
        claim = self._execute(
            self.client.table(HEADER).update({
                "writer_token": self.writer_token,
                "lease_until": (now + WRITER_LEASE).isoformat(),
            }).eq("scan_id", scan_id).eq("status", "pending")
            .or_(f"lease_until.is.null,lease_until.lt.{now.isoformat()}").select("scan_id")
        )
        if len(claim) != 1:
            raise SyncRecoveryError("Another writer holds the synchronization journal")
        try:
            compressed = self._load_chunks(scan_id, header["chunk_count"])
            return decode_snapshot(compressed, header["payload_sha256"],
                                   scan_id=scan_id, identity=identity)
        except Exception as exc:
            self.release_after_error(scan_id, exc)
            raise

    def _transition(self, scan_id: str, status: str, values: dict[str, Any]) -> None:
        rows = self._execute(
            self.client.table(HEADER).update(values).eq("scan_id", scan_id)
            .eq("status", status).eq("writer_token", self.writer_token).select("scan_id")
        )
        if len(rows) != 1:
            raise SyncRecoveryError("Synchronization journal writer or state changed")

    def release(self, scan_id: str) -> None:
        self._transition(scan_id, "pending", {"writer_token": None, "lease_until": None})

    def release_after_error(self, scan_id: str, original: Exception) -> None:
        try:
            self.release(scan_id)
        except SyncRecoveryError:
            original.add_note("Recovery lease release could not be confirmed")

    def complete(self, scan_id: str) -> None:
        self._transition(scan_id, "pending", {
            "status": "complete",
            "completed_at": self.now().isoformat(),
            "writer_token": None,
            "lease_until": None,
        })
