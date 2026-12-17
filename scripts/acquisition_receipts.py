"""Append-only, public-safe evidence for a single dashboard attempt."""

from collections import Counter
from dataclasses import asdict
from datetime import datetime, timezone
from hashlib import sha256
import json
from pathlib import Path
from threading import Lock

from scripts.public_ci_report import classify_scan_reason
from src.scraper.company_careers.models import CoverageStatus
from src.scraper.company_careers.source_cooldown import _parse_timestamp, source_health_key
from src.scraper.company_careers.source_health import SourceHealthCode

HEALTH = {code.value for code in SourceHealthCode}
STATUS = {value for key, value in vars(CoverageStatus).items() if key.isupper()}
TERMINALS = {"authoritative_total", "complete_collection_response", "terminal_page",
             "workday_traversal", "validated_empty_collection", "search_terms_terminal", "search_terms_exhausted",
             "explicit_final_page", "disabled_next_control", "has_more_false"}


def _date(value):
    parsed = _parse_timestamp(value)
    return parsed.isoformat() if parsed else None


def _count(value):
    return value if type(value) is int and 0 <= value <= 100_000_000 else None


class AcquisitionReceipts:
    def __init__(self, path: Path):
        self.path = path
        self.lock = Lock()
        self.sequence = 0
        self.requests = Counter()
        self.posts = Counter()
        self.invoked = set()
        self.unmetered = set()
        self.enumerated = {}

    def _write(self, event, **fields):
        # One writer in the dashboard parent, including isolated lane events.
        # A torn final line cannot invalidate earlier, closed records.
        with self.lock:
            self.sequence += 1
            row = dict(v=1, seq=self.sequence, at=datetime.now(timezone.utc).isoformat(),
                       event=event, **fields)
            with self.path.open("a", encoding="utf-8") as stream:
                stream.write(json.dumps(row, separators=(",", ":"), allow_nan=False) + "\n")

    def start(self, targets, resume):
        self.path.touch(exist_ok=False, mode=0o600)
        self._write("run", configured=len(targets), resume=bool(resume))
        if not resume:
            for source, target in enumerate(targets, 1):
                key = source_health_key(target)
                config = json.dumps(asdict(target), sort_keys=True, separators=(",", ":"), default=str)
                self._write("configured", config_sha256=sha256(config.encode()).hexdigest(), source=source, key_sha256=sha256(key.encode()).hexdigest(),
                            workday=target.platform == "workday",
                            discovery=target.inventory_authority.value == "discovery_only")

    def public(self, event):
        # Only validated numeric/enum events from PublicCIReporter. Never copy
        # the private channel, source names, error strings or job fields.
        if event["type"] in {"stage", "workday_post", "workday_deferral", "acquisition_summary",
                             "scan_summary", "sync_summary", "run_summary", "workday_partition_cost",
                             "workday_partition_leaves", "workday_partition_decision"}:
            self._write("public", data=event)

    def observe(self, kind, source, *facts):
        if type(source) is not int or source < 1:
            return
        if kind == "plan":
            decision, position, until = facts
            if decision in {"selected", "admitted", "overflow", "excluded", "adaptive",
                            "warm", "recovery", "unverified"}:
                self._write(kind, source=source, decision=decision, position=_count(position),
                            cooldown_until=_date(until))
        elif kind == "cooldown":
            state, = facts
            deadline = state.get("cooldown_until") if state else None
            self._write(kind, source=source, present=state is not None,
                        invalid_deadline=deadline is not None and _date(deadline) is None,
                        until=_date(deadline), updated=_date((state or {}).get("updated_at")),
                        streak=_count((state or {}).get("consecutive_transient_failures")))
        elif kind == "invoke":
            self.invoked.add(source)
            if not facts[0]:
                self.unmetered.add(source)
            self._write(kind, source=source, metered=bool(facts[0]))
        elif kind == "dispatch":
            channel, = facts
            if channel not in {"GET", "POST", "other", "browser", "listing"}:
                return
            self.requests[source] += 1
            self.posts[source] += channel == "listing"
            self._write(kind, source=source, channel=channel, ordinal=self.requests[source])
        elif kind == "response":
            status, *context = facts
            if type(status) is int and 100 <= status <= 599:
                host, retry = context or (None, None)
                self._write(kind, source=source, status=status,
                            host_sha256=sha256(host.encode()).hexdigest() if host else None,
                            retry_after=retry if type(retry) is bool else None)
        elif kind == "enumerated":
            self.enumerated[source] = facts[0] if type(facts[0]) is bool else None
            self._write(kind, source=source, confirmed=self.enumerated[source])
        elif kind == "terminal":
            result, = facts
            evidence = result.terminal_evidence_type
            identity = result.source_identity_status
            # The legacy operational payload defaults to full inventory even
            # for a skipped slot. Report only the authority actually earned.
            authority = result.result_authority.value
            if authority == "authoritative_inventory" and not result.authoritative_for_absence:
                authority = "incomplete"
            self._write(
                kind, source=source, invoked=source in self.invoked,
                requests=None if source in self.unmetered else self.requests[source],
                listing_posts=None if source in self.unmetered else self.posts[source],
                enumeration=self.enumerated.get(source),
                host_approved=result.host_remained_approved if type(result.host_remained_approved) is bool else None,
                complete=bool(result.scan_complete),
                state=result.scan_health if result.scan_health in {"complete", "failed", "incomplete"} else None,
                status=result.status if result.status in STATUS else None,
                reason=classify_scan_reason(result),
                health=result.source_health_code if result.source_health_code in HEALTH else None,
                identity=identity if identity in {"verified", "validated", "failed"} else "unproven",
                provider_until=_date(result.provider_retry_at),
                deferral=result.status == CoverageStatus.COOLDOWN_SKIPPED,
                terminal=evidence if evidence in TERMINALS else ("other" if evidence else None),
                continuation=bool(result.has_more or result.next_url_present or result.next_cursor_present
                                  or result.next_page is not None),
                authority=authority, absence=result.authoritative_for_absence,
                **{key: _count(getattr(result, key)) for key in (
                    "pages_requested", "pages_completed", "page_count", "result_count", "end_index",
                    "total_available", "inventory_items_collected",
                    "hydrated_items", "unreadable_items", "rejected_items", "rejected_record_count",
                    "fetched_count", "redirect_count")},
                **{key: bool(getattr(result, key)) for key in (
                    "terminal_page_observed", "authoritative_total_present", "inventory_complete",
                    "collection_changed_during_scan", "safety_limit_reached", "pagination_evidence_malformed",
                    "pagination_evidence_conflicting", "complete_collection_response")},
            )
