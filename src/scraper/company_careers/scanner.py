"""Company career-site scanner orchestration."""

from __future__ import annotations

from concurrent.futures import Future, ThreadPoolExecutor
from contextlib import nullcontext
from dataclasses import dataclass
from datetime import datetime, timezone
from functools import partial
from pathlib import Path
import re
from threading import Event
from typing import Any, Callable, Iterable, List, Mapping, Optional, Sequence

import requests

from src.scraper.company_careers.adapters import (
    adp,
    amazon,
    apple,
    avature,
    ashby,
    bamboohr,
    beesite,
    atlassian,
    browser_rendered_html,
    clearcompany,
    cornerstone_csod,
    dayforce,
    deel,
    eightfold,
    embedded_data,
    exalead,
    first_party_json,
    google,
    greenhouse,
    hawksearch_v2,
    hibob,
    ibm_search,
    icims,
    jobvite,
    lever,
    meta,
    mcloud_cws,
    oracle_recruiting,
    paycor,
    peoplesoft,
    phenom,
    public_json,
    sap_successfactors,
    shopify,
    smartrecruiters,
    source_xml,
    static_html,
    startdate,
    talentbrew,
    teamtailor,
    uber,
    ukg_pro,
    workday,
)
from src.scraper.company_careers.models import (
    AdapterError,
    DEFAULT_SOURCE_SCOPE,
    AdapterResult,
    CompanyCareersReport,
    CompanyScanResult,
    CompanyTarget,
    CoverageStatus,
    InventoryItem,
    InventoryAuthority,
    JobRecord,
    SourceScanMetadata,
    adapter_exception_metadata,
    clear_source_scan_metadata,
    source_scan_metadata,
)
from src.scraper.company_careers.incremental import ResultAuthority
from src.scraper.company_careers.acquisition_reporting import enumeration_completed
from src.scraper.company_careers.failure_diagnostics import AcquisitionFailureObservation
from src.source_failure_schema import DIAGNOSTIC_ADAPTERS
from src.scraper.company_careers.registry import DEFAULT_REGISTRY_PATH, load_target_companies
from src.scraper.company_careers.relevance import is_relevant_job
from src.scraper.company_careers.parent_sources import (
    DEFAULT_PARENT_MAPPING_PATH,
    DEFAULT_ORIGINAL_COMPANY_INVENTORY_PATH,
    ParentSourceMapping,
    annotate_child_brand_metadata,
    load_parent_source_mappings,
    original_company_coverage,
)
from src.scraper.company_careers.workday_admission import (
    SCAN_INTERVAL_SECONDS,
    has_authoritative_workday_binding,
    order_workday_candidates,
)
from src.scraper.company_careers.workday_lane import WorkdayLane
from src.scraper.company_careers.workday_resumption import ResumptionThrottle
from src.scraper.company_careers.workday_telemetry import WorkdayTelemetry
from src.scraper.company_careers.workday_throttle import (
    WorkdayThrottle,
    WorkdayListingSession,
    WorkdayRateLimit,
    WorkdayRedirect,
)
from src.scraper.company_careers.source_health import finalize_source_scan
from src.scraper.company_careers.source_cooldown import (
    _parse_timestamp,
    cooldown_active,
    expired_workday_cooldown_priority,
    source_health_key,
)


AdapterFn = Callable[[requests.Session, CompanyTarget, int], AdapterResult]
JobFilterFn = Callable[[JobRecord], Optional[str]]
LocationFilterFn = Callable[[JobRecord], Optional[str]]
SessionFactory = Callable[[], requests.Session]
ResultObserver = Callable[[CompanyScanResult], None]
DEFAULT_SCAN_WORKERS = 6
WORKDAY_RECOVERY_SOURCES_PER_SCAN = 16
WORKDAY_RECOVERY_IDENTITY_UNAVAILABLE = "workday_recovery_identity_unavailable"


def _observe_eightfold_enumeration(
    metadata: SourceScanMetadata, inventory_count: int | None = None,
) -> None:
    receipt = metadata.get("eightfold_terminal")
    if receipt is None:
        return
    try:
        if "enumeration_complete" not in receipt:
            if inventory_count is None:
                inventory_count = int(metadata.get("jobs_normalized") or 0)
            metadata["eightfold_terminal"] = {
                **receipt,
                "enumeration_complete": enumeration_completed(metadata, inventory_count),
            }
    except Exception:
        # Omit a broken observation and preserve the operational source result.
        metadata.pop("eightfold_terminal", None)


def _completion_result_fields(metadata: SourceScanMetadata) -> dict[str, Any]:
    """Copy the stable completeness contract into persisted coverage rows."""
    return {
        "eightfold_terminal": metadata.get("eightfold_terminal"),
        "scan_complete": bool(metadata["scan_complete"]),
        "scan_completeness_reason": str(metadata["scan_completeness_reason"]),
        "total_available": metadata["total_available"],
        "authoritative_total_present": bool(
            metadata.get("authoritative_total_present")
        ),
        "pages_requested": int(metadata["pages_requested"]),
        "provider_retry_at": metadata.get("provider_retry_at"),
        "transport_failure": metadata.get("transport_failure"),
        "pages_completed": int(metadata["pages_completed"]),
        "stop_reason": str(metadata["stop_reason"]),
        "safety_limit_reached": bool(metadata["safety_limit_reached"]),
        "terminal_evidence_type": metadata.get("terminal_evidence_type"),
        "terminal_evidence_value": metadata.get("terminal_evidence_value"),
        "has_more": metadata.get("has_more"),
        "next_url_present": metadata.get("next_url_present"),
        "next_cursor_present": metadata.get("next_cursor_present"),
        "next_page": metadata.get("next_page"),
        "page_count": metadata.get("page_count"),
        "result_count": metadata.get("result_count"),
        "end_index": metadata.get("end_index"),
        "disabled_next_control": bool(metadata.get("disabled_next_control")),
        "explicit_final_page": bool(metadata.get("explicit_final_page")),
        "terminal_page_observed": bool(metadata.get("terminal_page_observed")),
        "complete_collection_response": bool(
            metadata.get("complete_collection_response")
        ),
        "scan_state": str(metadata.get("scan_state") or "incomplete"),
        "source_health_code": str(
            metadata.get("source_health_code") or "pagination_unproven"
        ),
        "source_activation_state": str(
            metadata.get("source_activation_state") or "active"
        ),
        "positive_inventory_usable": bool(
            metadata.get("positive_inventory_usable")
        ),
        "jobs_collected": int(metadata.get("jobs_collected") or 0),
        "inventory_items_collected": int(
            metadata.get("inventory_items_collected") or 0
        ),
        "hydrated_items": int(metadata.get("hydrated_items") or 0),
        "unreadable_items": int(metadata.get("unreadable_items") or 0),
        "rejected_items": int(metadata.get("rejected_items") or 0),
        "inventory_complete": bool(metadata.get("inventory_complete")),
        "hydration_complete": bool(metadata.get("hydration_complete", True)),
        "original_configured_url": metadata.get("original_configured_url"),
        "final_url": metadata.get("final_url"),
        "final_host": metadata.get("final_host"),
        "redirect_count": int(metadata.get("redirect_count") or 0),
        "host_remained_approved": metadata.get("host_remained_approved"),
        "source_identity_status": str(
            metadata.get("source_identity_status") or "unproven"
        ),
        "rejected_record_count": int(metadata.get("rejected_record_count") or 0),
        "collection_changed_during_scan": bool(
            metadata.get("collection_changed_during_scan")
        ),
        "detail_requests_coupled": bool(metadata.get("detail_requests_coupled")),
        "pagination_evidence_status": str(
            metadata.get("pagination_evidence_status") or "unproven"
        ),
        "pagination_evidence_conflicting": bool(
            metadata.get("pagination_evidence_conflicting")
        ),
        "pagination_evidence_malformed": bool(
            metadata.get("pagination_evidence_malformed")
        ),
        "pagination_evidence_diagnostics": list(
            metadata.get("pagination_evidence_diagnostics") or []
        ),
    }


ADAPTERS: dict[str, AdapterFn] = {
    "adp": adp.fetch_jobs,
    "apple": apple.fetch_jobs,
    "greenhouse": greenhouse.fetch_jobs,
    "lever": lever.fetch_jobs,
    "ashby": ashby.fetch_jobs,
    "workday": workday.fetch_jobs,
    "oracle_recruiting": oracle_recruiting.fetch_jobs,
    "phenom": phenom.fetch_jobs,
    "sap_successfactors": sap_successfactors.fetch_jobs,
    "eightfold": eightfold.fetch_jobs,
    "avature": avature.fetch_jobs,
    "icims": icims.fetch_jobs,
    "jobvite": jobvite.fetch_jobs,
    "public_json": public_json.fetch_jobs,
    "first_party_json": first_party_json.fetch_jobs,
    "source_xml": source_xml.fetch_jobs,
    "static_html": static_html.fetch_jobs,
    "javascript_embedded_data": embedded_data.fetch_jobs,
    "exalead": exalead.fetch_jobs,
    "browser_rendered_html": browser_rendered_html.fetch_jobs,
    "clearcompany": clearcompany.fetch_jobs,
    "cornerstone_csod": cornerstone_csod.fetch_jobs,
    "dayforce": dayforce.fetch_jobs,
    "deel": deel.fetch_jobs,
    "bamboohr": bamboohr.fetch_jobs,
    "beesite": beesite.fetch_jobs,
    "startdate": startdate.fetch_jobs,
    "talentbrew": talentbrew.fetch_jobs,
    "teamtailor": teamtailor.fetch_jobs,
    "smartrecruiters": smartrecruiters.fetch_jobs,
    "hawksearch_v2": hawksearch_v2.fetch_jobs,
    "hibob": hibob.fetch_jobs,
    "ukg_pro": ukg_pro.fetch_jobs,
    "paycor": paycor.fetch_jobs,
    "peoplesoft": peoplesoft.fetch_jobs,
    "mcloud_cws": mcloud_cws.fetch_jobs,
    "amazon": amazon.fetch_jobs,
    "custom:amazon": amazon.fetch_jobs,
    "shopify": shopify.fetch_jobs,
    "custom:shopify": shopify.fetch_jobs,
    "google": google.fetch_jobs,
    "custom:google": google.fetch_jobs,
    "meta": meta.fetch_jobs,
    "custom:meta": meta.fetch_jobs,
    "atlassian": atlassian.fetch_jobs,
    "custom:atlassian": atlassian.fetch_jobs,
    "uber": uber.fetch_jobs,
    "custom:uber": uber.fetch_jobs,
    "ibm_search": ibm_search.fetch_jobs,
    "custom:ibm_search": ibm_search.fetch_jobs,
}


@dataclass
class _WorkdayRecoveryPlan:
    staged: list[tuple[int, CompanyTarget]]
    overflow: list[tuple[int, CompanyTarget]]
    admitted: list[tuple[int, CompanyTarget]]
    identity_blocked: list[tuple[int, CompanyTarget]] | None


class CompanyCareersScanner:
    def __init__(
        self,
        targets: Optional[List[CompanyTarget]] = None,
        config_path: str = DEFAULT_REGISTRY_PATH,
        session: Optional[requests.Session] = None,
        session_factory: SessionFactory = requests.Session,
        max_workers: int = DEFAULT_SCAN_WORKERS,
        timeout: int = 60,
        parent_source_mappings: Optional[Sequence[ParentSourceMapping]] = None,
        parent_mapping_path: str = DEFAULT_PARENT_MAPPING_PATH,
        original_company_inventory_path: str = DEFAULT_ORIGINAL_COMPANY_INVENTORY_PATH,
        cooldown_states: Optional[Mapping[str, Mapping[str, Any]]] = None,
        as_of: Optional[datetime] = None,
        result_observer: Optional[ResultObserver] = None,
        workday_telemetry: Optional[WorkdayTelemetry] = None,
        workday_lane: Optional[WorkdayLane] = None,
        workday_recovery_identity_gate: bool = False,
    ):
        self.targets = (
            targets
            if targets is not None
            else load_target_companies(
                config_path,
                apply_reliability_repairs=(
                    Path(config_path).resolve() == Path(DEFAULT_REGISTRY_PATH).resolve()
                ),
            )
        )
        if int(max_workers) < 1:
            raise ValueError("max_workers must be at least 1")
        self.session = session
        self._session_factory = session_factory
        # Injected sessions are normally deterministic test doubles and may not
        # be thread-safe. Production callers get one isolated Session per source.
        self.max_workers = 1 if session is not None else int(max_workers)
        self.timeout = timeout
        self.cooldown_states = {
            str(key): dict(value) for key, value in (cooldown_states or {}).items()
        }
        self.as_of = as_of or datetime.now(timezone.utc)
        self.result_observer = result_observer
        self.workday_telemetry = workday_telemetry
        self.workday_lane = workday_lane
        self.workday_recovery_identity_gate = workday_recovery_identity_gate
        self.original_company_inventory_path = original_company_inventory_path
        self.parent_source_mappings = list(
            parent_source_mappings
            if parent_source_mappings is not None
            else load_parent_source_mappings(parent_mapping_path)
        )

    def scan(
        self,
        keywords: Optional[str] = None,
        locations: Optional[Iterable[str]] = None,
        max_jobs_per_company: Optional[int] = None,
        job_filter: Optional[JobFilterFn] = None,
        location_filter: Optional[LocationFilterFn] = None,
    ) -> CompanyCareersReport:
        """Scan one registry, sharing a single Chromium process when needed."""
        options = dict(
            keywords=keywords,
            locations=locations,
            max_jobs_per_company=max_jobs_per_company,
            job_filter=job_filter,
            location_filter=location_filter,
        )
        if not any(target.platform == "browser_rendered_html" for target in self.targets):
            return self._scan(**options)
        browser_batch = browser_rendered_html.BrowserBatch(timeout=self.timeout)
        try:
            browser_batch.__enter__()
        except Exception as exc:
            return self._scan(browser_batch_error=exc, **options)
        try:
            return self._scan(browser_batch=browser_batch, **options)
        finally:
            try:
                browser_batch.close()
            except Exception:
                # Browser cleanup cannot invalidate already-contained source
                # results or prevent publication of independent HTTP sources.
                pass

    def _scan(
        self,
        keywords: Optional[str] = None,
        locations: Optional[Iterable[str]] = None,
        max_jobs_per_company: Optional[int] = None,
        job_filter: Optional[JobFilterFn] = None,
        location_filter: Optional[LocationFilterFn] = None,
        browser_batch: Optional[browser_rendered_html.BrowserBatch] = None,
        browser_batch_error: Optional[Exception] = None,
    ) -> CompanyCareersReport:
        results: list[Optional[CompanyScanResult]] = [None] * len(self.targets)
        indexed_targets = list(enumerate(self.targets))

        scan_target = partial(
            self._scan_target_and_observe,
            keywords=keywords,
            locations=locations,
            max_jobs_per_company=max_jobs_per_company,
            job_filter=job_filter,
            location_filter=location_filter,
        )
        scan_http_target = partial(scan_target, browser_batch=None, browser_batch_error=None)
        scan_local_target = partial(
            scan_target, browser_batch=browser_batch, browser_batch_error=browser_batch_error,
        )
        if self.workday_lane is None:
            recovery_plan = self._plan_workday_recovery()
            workday_targets, deferred = recovery_plan.staged, recovery_plan.overflow
            adaptive_candidates = []
        else:
            recovery_plan = None
            adaptive_candidates = order_workday_candidates(
                [pair for pair in indexed_targets if pair[1].platform == "workday"],
                self.cooldown_states, self.as_of, self.workday_lane.profile,
            )
            workday_targets = [(candidate.index, candidate.target) for candidate in adaptive_candidates]
            deferred = []
        identity_blocked = recovery_plan.identity_blocked if recovery_plan is not None else None
        if workday_targets or identity_blocked:
            staged = {index for index, _ in (*workday_targets, *deferred, *(identity_blocked or ()))}
            indexed_targets = [pair for pair in indexed_targets if pair[0] not in staged]
        if self.workday_telemetry is not None:
            self.workday_telemetry.start_acquisition(
                self.targets, deferred, adaptive=bool(adaptive_candidates),
                identity_blocked=identity_blocked,
                recovery_admitted=recovery_plan.admitted if recovery_plan is not None else (),
            )
            try:
                self.workday_telemetry.queue(
                    staged=workday_targets, shared=indexed_targets, deferred=deferred,
                    recovery_limit=WORKDAY_RECOVERY_SOURCES_PER_SCAN,
                    identity_blocked=identity_blocked or (),
                )
                recovery = {i for i, _ in recovery_plan.admitted} if recovery_plan else set()
                for decision, entries in (
                    ("adaptive" if adaptive_candidates else "selected", workday_targets),
                    ("selected", indexed_targets), ("overflow", deferred), ("excluded", identity_blocked or ()),
                ):
                    for position, (i, target) in enumerate(entries, 1):
                        state = self.cooldown_states.get(source_health_key(target), {})
                        self.workday_telemetry.receipt("plan", i + 1, "admitted" if i in recovery else decision,
                                                       position, state.get("cooldown_until"))
            except Exception:
                # The existing queues can run without a telemetry report.
                pass

        session_owner = getattr(self._session_factory, "__self__", None)
        if isinstance(session_owner, WorkdayThrottle) and self.workday_lane is None:
            for target in self.targets:
                if target.platform == "workday":
                    state = self.cooldown_states.get(source_health_key(target), {})
                    if cooldown_active(state, as_of=self.as_of):
                        session_owner.hold_until(workday._expected_workday_host(target),
                                                 _parse_timestamp(state["cooldown_until"]).timestamp())
        trial = session_owner if (
            recovery_plan is not None and self.workday_recovery_identity_gate and self.session is None
            and isinstance(session_owner, ResumptionThrottle)
        ) else None
        admitted = {index for index, _ in recovery_plan.admitted} if trial is not None else set()
        retained = None

        def scan_workday() -> None:
            nonlocal retained
            if adaptive_candidates:
                for index, result in self.workday_lane.scan(
                    adaptive_candidates, self.cooldown_states, self.as_of, self.timeout,
                    self.parent_source_mappings, scan_http_target.keywords, self.workday_telemetry,
                ):
                    results[index] = self._observe_result(result, index=index)
                return
            # Keep this order at the physical provider boundary. Independent
            # adapters can still progress in the other workers.
            for index, target in workday_targets:
                if (trial is None or retained is not None or index not in admitted
                        or not trial.approval.matches(target)):
                    results[index] = scan_http_target(target)
                    continue
                posts_before = trial.posts
                result = self._scan_target(
                    target, browser_batch=None, browser_batch_error=None, **scan_target.keywords,
                )
                if (
                    result.status == CoverageStatus.COOLDOWN_SKIPPED
                    and result.error_type == "rate_limit_backpressure"
                    and trial.posts == posts_before
                    and trial.approval.url not in trial.contacted
                    and trial.eligible(target, self.targets, self.cooldown_states)
                ):
                    retained = index, result
                else:
                    results[index] = self._observe_result(result, index=index)

            if retained is not None:
                index, initial = retained
                result = trial.resume(
                    initial, targets=self.targets, states=self.cooldown_states, timeout=self.timeout,
                    mappings=self.parent_source_mappings, options=scan_target.keywords,
                    telemetry=self.workday_telemetry, source=index + 1,
                )
                results[index] = self._observe_result(result, index=index)

        greenhouse_hold = Event()
        if self.max_workers == 1:
            scan_workday()
            for index, target in indexed_targets:
                results[index] = scan_local_target(target, greenhouse_hold=greenhouse_hold)
        else:
            browser_targets = [
                pair for pair in indexed_targets
                if pair[1].platform == "browser_rendered_html"
            ]
            worker_targets = [
                pair for pair in indexed_targets
                if pair[1].platform != "browser_rendered_html"
            ]
            worker_count = min(self.max_workers, max(1, len(worker_targets) + bool(workday_targets)))
            with ThreadPoolExecutor(
                max_workers=worker_count,
                thread_name_prefix="job-radar-source",
            ) as executor:
                workday_future = executor.submit(scan_workday) if workday_targets else None
                futures: dict[Future[CompanyScanResult], int] = {
                    executor.submit(scan_http_target, target, greenhouse_hold=greenhouse_hold): index
                    for index, target in worker_targets
                }
                # Playwright's sync API stays on the owning thread and reuses a
                # single Chromium process, while ordinary HTTP sources progress.
                for index, target in browser_targets:
                    results[index] = scan_local_target(target)
                for future, index in futures.items():
                    results[index] = future.result()
                if workday_future is not None:
                    workday_future.result()

        for index, target in deferred:
            results[index] = self._observe_result(CompanyScanResult(
                target=target,
                status=CoverageStatus.COOLDOWN_SKIPPED,
                scan_completeness_reason="workday_recovery_deferred",
                stop_reason="workday_recovery_deferred",
                remediation="Wait for admission in a later Workday recovery batch.",
            ))
        for index, target in identity_blocked or ():
            results[index] = self._observe_result(CompanyScanResult(
                target=target,
                status=CoverageStatus.COOLDOWN_SKIPPED,
                scan_completeness_reason=WORKDAY_RECOVERY_IDENTITY_UNAVAILABLE,
                stop_reason=WORKDAY_RECOVERY_IDENTITY_UNAVAILABLE,
                source_health_code="cooldown_skipped",
                remediation="Review the configured Workday binding and inventory authority.",
            ), index=index)

        ordered_results = [result for result in results if result is not None]
        if len(ordered_results) != len(self.targets):
            raise RuntimeError("Company scan aggregation lost a source result")
        if trial is not None and retained is None:
            trial.report_unretained(ordered_results, admitted, self.cooldown_states, self.workday_telemetry)
        return CompanyCareersReport(
            results=ordered_results,
            mapped_coverage=self._mapped_coverage(ordered_results),
            original_coverage=original_company_coverage(
                self.targets,
                self.parent_source_mappings,
                inventory_path=self.original_company_inventory_path,
            ),
        )

    def _plan_workday_recovery(self) -> _WorkdayRecoveryPlan:
        healthy = []
        ordinary = []
        recovery = []
        for index, target in enumerate(self.targets):
            if target.platform != "workday":
                continue
            state = self.cooldown_states.get(source_health_key(target), {})
            last_success = state.get("last_successful_authoritative_inventory")
            priority = expired_workday_cooldown_priority(state, as_of=self.as_of)
            if priority is not None:
                recovery.append((priority, not last_success, index, target))
            elif last_success:
                healthy.append((index, target))
            else:
                ordinary.append((index, target))
        identity_blocked = [] if self.workday_recovery_identity_gate else None
        if not recovery:
            return _WorkdayRecoveryPlan([], [], [], identity_blocked)

        # Protect current coverage, then admit eligible recovery before cold
        # boards can use the shared rate-limit window. Oldest observations lead
        # to keep the queue moving. Historical success breaks synchronized ties.
        recovery.sort(key=lambda entry: entry[:3])
        eligible = []
        for _, _, index, target in recovery:
            if identity_blocked is not None and not has_authoritative_workday_binding(target):
                identity_blocked.append((index, target))
            else:
                eligible.append((index, target))
        # A pause leaves updated_at untouched. Replaying a fixed prefix can
        # therefore starve the same boards indefinitely. Rotate one proven
        # recovery opportunity, keeping warm priority and the other 15 ranks.
        if identity_blocked is not None and len(eligible) > 1:
            proven = sorted(
                pair for pair in eligible
                if (success := _parse_timestamp(self.cooldown_states[source_health_key(pair[1])].get(
                    "last_successful_authoritative_inventory"
                ))) is not None and success <= self.as_of
            )
            if proven:
                slot = int(self.as_of.timestamp()) // SCAN_INTERVAL_SECONDS
                head = proven[slot % len(proven)]
                eligible.remove(head)
                eligible.insert(0, head)
        admitted = eligible[:WORKDAY_RECOVERY_SOURCES_PER_SCAN]
        return _WorkdayRecoveryPlan(
            healthy + admitted + ordinary, eligible[WORKDAY_RECOVERY_SOURCES_PER_SCAN:],
            admitted, identity_blocked,
        )

    def _scan_target_and_observe(self, target: CompanyTarget, **options: Any) -> CompanyScanResult:
        """Report a contained result without making reporting scan-critical."""

        return self._observe_result(self._scan_target(target, **options))

    def _observe_result(
        self, result: CompanyScanResult, *, index: int | None = None,
    ) -> CompanyScanResult:
        if self.workday_telemetry is not None:
            self.workday_telemetry.observe_acquisition("terminal", result, index)
            self.workday_telemetry.terminal_receipt(result, index)
        if self.workday_telemetry is not None and result.target.platform == "workday":
            try:
                self.workday_telemetry.result(result, self.cooldown_states)
            except Exception:
                pass
        if self.result_observer is not None:
            try:
                self.result_observer(result)
            except Exception:
                # Observability cannot change scan state, source authority, or
                # lifecycle behavior. The CI wrapper separately reports a
                # missing/malformed public channel.
                pass
        return result

    def _scan_target(
        self,
        target: CompanyTarget,
        *,
        keywords: Optional[str],
        locations: Optional[Iterable[str]],
        max_jobs_per_company: Optional[int],
        job_filter: Optional[JobFilterFn],
        location_filter: Optional[LocationFilterFn],
        browser_batch: Optional[browser_rendered_html.BrowserBatch],
        browser_batch_error: Optional[Exception],
        greenhouse_hold: Event | None = None,
    ) -> CompanyScanResult:
        """Scan one source and contain every adapter/session failure to it."""
        cooldown_state = self.cooldown_states.get(source_health_key(target))
        if cooldown_active(cooldown_state, as_of=self.as_of):
            return CompanyScanResult(
                target=target,
                status=CoverageStatus.COOLDOWN_SKIPPED,
                scan_complete=False,
                scan_completeness_reason="cooldown_active",
                stop_reason="cooldown_active",
                scan_state="incomplete",
                source_health_code="cooldown_skipped",
                source_activation_state=target.source_activation,
                error_type="cooldown_skipped",
                remediation=(
                    "Run a normal recovery probe after cooldown expiry; no absence "
                    "evidence was produced by this skipped source."
                ),
            )
        adapter = ADAPTERS.get(target.platform)
        if adapter is greenhouse.fetch_jobs and greenhouse_hold is not None:
            if greenhouse_hold.is_set():
                return CompanyScanResult(
                    target=target, status=CoverageStatus.COOLDOWN_SKIPPED,
                    scan_complete=False, scan_state="incomplete",
                    source_health_code="cooldown_skipped", error_type="rate_limit_backpressure",
                    stop_reason="rate_limit_backpressure",
                    scan_completeness_reason="rate_limit_backpressure",
                    source_activation_state=target.source_activation,
                )
            adapter = partial(adapter, hold=greenhouse_hold)
        use_browser_batch = target.platform == "browser_rendered_html" and browser_batch is not None
        if target.platform == "browser_rendered_html" and browser_batch_error is not None:
            message = f"{browser_batch_error.__class__.__name__}: {browser_batch_error}"
            error_type, remediation = self._adapter_failure_details(message, target)
            return CompanyScanResult(
                target=target,
                status=CoverageStatus.FAILED_TECHNICAL,
                error=message,
                error_type=error_type,
                remediation=remediation,
                scan_complete=False,
                scan_completeness_reason="browser_batch_startup_failure",
                stop_reason="browser_batch_startup_failure",
                scan_state="failed",
                source_health_code="source_unreachable",
                source_activation_state=target.source_activation,
                failure_diagnostic=(
                    AcquisitionFailureObservation(target.platform).failure({}, exc=browser_batch_error)
                    if self.result_observer is not None else None
                ),
            )
        if target.platform in {"manual", "manual_review"}:
            return CompanyScanResult(
                target=target,
                status=CoverageStatus.MANUAL_REVIEW_REQUIRED,
                error=f"Manual review required for platform: {target.platform}",
                error_type="manual_review_required",
                remediation="Add a reusable adapter or verify this company manually.",
                scan_state="failed",
                source_health_code="pagination_unproven",
                source_activation_state=target.source_activation,
            )
        if adapter is None and not use_browser_batch:
            return CompanyScanResult(
                target=target,
                status=CoverageStatus.NOT_IMPLEMENTED,
                error=f"No adapter registered for platform: {target.platform}",
                error_type="not_implemented",
                remediation="Register an adapter for this platform or mark the company manual_review.",
                scan_state="failed",
                source_health_code="source_unreachable",
                source_activation_state=target.source_activation,
            )

        adapter_session: Optional[requests.Session] = None
        close_adapter_session = self.session is None
        observation = (
            AcquisitionFailureObservation(target.platform)
            if self.result_observer is not None and target.platform in DIAGNOSTIC_ADAPTERS else None
        )
        try:
            adapter_session = (
                self.session if self.session is not None else self._session_factory()
            )
            if self.workday_telemetry is not None:
                source = self.workday_telemetry.source(target)
                managed = isinstance(adapter_session, WorkdayListingSession)
                self.workday_telemetry.receipt("invoke", source, managed or use_browser_batch)
                if use_browser_batch:
                    browser_batch.dispatch = lambda: self.workday_telemetry.receipt("dispatch", source, "browser")
                elif managed and source is not None:
                    adapter_session.telemetry = self.workday_telemetry
                    adapter_session.telemetry_source = source
            clear_source_scan_metadata(adapter_session)
            if self.workday_telemetry is not None and self.workday_telemetry.acquisition_enabled:
                metered = target.platform == "workday" and isinstance(adapter_session, WorkdayListingSession)
                if metered:
                    adapter_session.acquisition_observer = lambda kind, *facts: (
                        self.workday_telemetry.observe_acquisition(kind, target, *facts)
                    )
                self.workday_telemetry.observe_acquisition("invocation", target, metered)
            with observation.watch(adapter_session) if observation is not None else nullcontext():
                if use_browser_batch:
                    adapter_output = browser_batch.fetch_jobs(target, self.timeout)
                else:
                    adapter_output = adapter(adapter_session, target, self.timeout)
            if not isinstance(adapter_output, AdapterResult):
                raise AdapterError("AdapterResult must contain explicit scan observations")
            for job in adapter_output.jobs:
                if not job.title.strip():
                    raise AdapterError("Malformed record with missing job title")
                if (job.company.casefold() != target.name.casefold()
                        or job.source_scope not in {DEFAULT_SOURCE_SCOPE, target.source_scope}):
                    raise AdapterError("Job employer or scope identity mismatch")
                job.source_scope = target.source_scope
            fetched_jobs = self._dedupe(adapter_output.jobs)
            scan_metadata = SourceScanMetadata.from_value(adapter_output.scan)
            if isinstance(adapter_session, WorkdayListingSession) and adapter_session.service_retry_at:
                scan_metadata["provider_retry_at"] = adapter_session.service_retry_at
            explicit_inventory = bool(adapter_output.inventory_items)
            inventory_items = adapter_output.inventory_items or tuple(
                InventoryItem(job.job_id, job.source)
                for job in fetched_jobs
                if job.job_id and job.source
            )
            item_failures = adapter_output.item_failures
            capabilities_used = adapter_output.capabilities_used
            crawl_mode = adapter_output.crawl_mode
            result_authority = adapter_output.result_authority
            # Explicit results are self-contained and must never inherit
            # observations left by a previous or nested invocation.
            clear_source_scan_metadata(adapter_session)
            inventory_keys = [
                (item.source.casefold(), item.item_id) for item in inventory_items
            ]
            if len(fetched_jobs) != len(adapter_output.jobs) or len(inventory_keys) != len(set(inventory_keys)):
                scan_metadata.update(
                    scan_complete=False,
                    scan_completeness_reason="duplicate_inventory_ids",
                    stop_reason="duplicate_inventory_ids",
                    pagination_evidence_malformed=True,
                )
            if any(not job.job_id.strip() or not job.source.strip() for job in fetched_jobs):
                scan_metadata.update(scan_complete=False, pagination_evidence_malformed=True,
                                     stop_reason="missing_inventory_identity")
            inventory_ids = {item.item_id for item in inventory_items}
            if any(failure.item_id not in inventory_ids for failure in item_failures):
                scan_metadata.update(
                    scan_complete=False,
                    scan_completeness_reason="item_failure_outside_inventory",
                    stop_reason="item_failure_outside_inventory",
                    pagination_evidence_malformed=True,
                )
            elif explicit_inventory:
                hydrated_keys = {(job.source.casefold(), job.job_id) for job in fetched_jobs}
                missing_keys = set(inventory_keys) - hydrated_keys
                if (
                    not hydrated_keys.issubset(inventory_keys)
                    or sorted(item_id for _, item_id in missing_keys)
                    != sorted(failure.item_id for failure in item_failures)
                ):
                    if scan_metadata.get("scan_complete") or scan_metadata.get(
                        "scan_completeness_reason"
                    ) in {None, "", "adapter_completeness_not_proven", "not_established"}:
                        scan_metadata.update(
                            scan_completeness_reason="inventory_accounting_mismatch",
                            stop_reason="inventory_accounting_mismatch",
                        )
                    scan_metadata.update(scan_complete=False, pagination_evidence_malformed=True)
            inventory_count = len(inventory_items) if explicit_inventory else len(fetched_jobs)
            _observe_eightfold_enumeration(scan_metadata, inventory_count)
            if self.workday_telemetry is not None:
                self.workday_telemetry.observe_acquisition(
                    "enumeration_result", target, scan_metadata, inventory_count,
                )
            scan_metadata["original_configured_url"] = _configured_source_url(target)
            fetched_jobs = [
                annotate_child_brand_metadata(job, self.parent_source_mappings)
                for job in fetched_jobs
            ]
            mapped_child_brand_counts = self._mapped_brand_counts(fetched_jobs)
            matched_jobs, exclusion_counts = self._filter_jobs(
                fetched_jobs,
                keywords,
                locations,
                job_filter=job_filter,
                location_filter=location_filter,
            )
            if max_jobs_per_company:
                limited_count = max(0, len(matched_jobs) - max_jobs_per_company)
                if limited_count:
                    exclusion_counts["limit"] = limited_count
                    scan_metadata["scan_complete"] = False
                    scan_metadata["scan_completeness_reason"] = (
                        "post_filter_safety_limit_reached"
                    )
                    scan_metadata["stop_reason"] = (
                        "post_filter_safety_limit_reached"
                    )
                    scan_metadata["safety_limit_reached"] = True
                matched_jobs = matched_jobs[:max_jobs_per_company]

            status = (
                CoverageStatus.FETCHED
                if matched_jobs
                else CoverageStatus.FETCHED_NO_MATCHING_ROLES
            )
            finalize_source_scan(
                scan_metadata,
                jobs_collected=len(fetched_jobs),
                inventory_items_collected=(
                    len(inventory_items) if explicit_inventory else None
                ),
                unreadable_items=sum(
                    failure.outcome == "unreadable" for failure in item_failures
                ),
                rejected_items=sum(
                    failure.outcome == "rejected" for failure in item_failures
                ),
                activation_state=target.source_activation,
                inventory_authority=target.inventory_authority,
            )
            discovery_failure = bool(
                target.inventory_authority is InventoryAuthority.DISCOVERY_ONLY
                and scan_metadata.get("scan_state") == "failed"
            )
            if scan_metadata.get("unverified_job_ownership"):
                # Do not create or reopen owners on a full-text mention alone.
                fetched_jobs = []
                matched_jobs = []
                inventory_items = ()
                status = CoverageStatus.FETCHED_NO_MATCHING_ROLES
            if discovery_failure:
                fetched_jobs = []
                matched_jobs = []
                inventory_items = ()
                status = CoverageStatus.FAILED_TECHNICAL
            if target.inventory_authority is InventoryAuthority.DISCOVERY_ONLY:
                effective_result_authority = (
                    ResultAuthority.POSITIVE_ONLY
                    if scan_metadata.get("positive_inventory_usable")
                    else ResultAuthority.INCOMPLETE
                )
            else:
                effective_result_authority = (
                    result_authority
                    if result_authority.value != "incomplete"
                    else (
                        ResultAuthority.AUTHORITATIVE_INVENTORY
                        if crawl_mode.value == "full_authoritative"
                        and scan_metadata["scan_complete"]
                        else result_authority
                    )
                )
            return CompanyScanResult(
                target=target,
                jobs=matched_jobs,
                normalized_jobs=fetched_jobs,
                inventory_items=inventory_items,
                item_failures=item_failures,
                capabilities_used=capabilities_used,
                crawl_mode=crawl_mode,
                result_authority=effective_result_authority,
                status=status,
                error_type=(
                    str(scan_metadata.get("source_health_code"))
                    if discovery_failure
                    else None
                ),
                remediation=(
                    "Repair the positive identity/record contract before using this source."
                    if discovery_failure
                    else None
                ),
                fetched_count=len(fetched_jobs),
                **_completion_result_fields(scan_metadata),
                exclusion_counts=exclusion_counts,
                mapped_child_brand_counts=mapped_child_brand_counts,
                failure_diagnostic=observation.failure(scan_metadata, item_failures) if observation else None,
            )
        except AdapterError as exc:
            scan_metadata = (
                adapter_exception_metadata(exc)
                or source_scan_metadata(adapter_session)
            )
            clear_source_scan_metadata(adapter_session)
            _observe_eightfold_enumeration(scan_metadata)
            scan_metadata["original_configured_url"] = _configured_source_url(target)
            error_type, remediation = self._adapter_failure_details(str(exc), target)
            if isinstance(adapter_session, WorkdayListingSession) and adapter_session.service_retry_at:
                scan_metadata["provider_retry_at"] = adapter_session.service_retry_at
            finalize_source_scan(
                scan_metadata,
                jobs_collected=int(scan_metadata.get("jobs_normalized") or 0),
                failed=True,
                failure_code=error_type,
                activation_state=target.source_activation,
                inventory_authority=target.inventory_authority,
            )
            return CompanyScanResult(
                target=target,
                status=CoverageStatus.FAILED_TECHNICAL,
                error=str(exc),
                error_type=error_type,
                remediation=remediation,
                failure_diagnostic=observation.failure(scan_metadata, exc=exc) if observation else None,
                **_completion_result_fields(scan_metadata),
            )
        except requests.RequestException as exc:
            if self.workday_telemetry is not None:
                self.workday_telemetry.observe_acquisition("failure", target, exc)
            scan_metadata = (
                adapter_exception_metadata(exc)
                or source_scan_metadata(adapter_session)
            )
            clear_source_scan_metadata(adapter_session)
            _observe_eightfold_enumeration(scan_metadata)
            scan_metadata["original_configured_url"] = _configured_source_url(target)
            if isinstance(adapter_session, WorkdayListingSession) and adapter_session.service_retry_at:
                scan_metadata["provider_retry_at"] = adapter_session.service_retry_at
            error_type = "request_error"
            status = CoverageStatus.FAILED_TECHNICAL
            remediation = "Verify network access and upstream availability."
            if isinstance(exc, WorkdayRateLimit):
                error_type = exc.reason
                if not exc.physical:
                    status = CoverageStatus.COOLDOWN_SKIPPED
                remediation = "Wait for Workday request admission and any source cooldown."
                scan_metadata["provider_retry_at"] = exc.retry_at
            elif isinstance(exc, WorkdayRedirect):
                error_type = "validation_identity_mismatch"
                remediation = "Verify the official CXS route and binding before following any redirect."
            elif isinstance(exc, requests.HTTPError) and exc.response is not None:
                status_code = exc.response.status_code
                if status_code == 429:
                    error_type, remediation = "rate_limited", "Wait for upstream rate-limit recovery."
                elif status_code in {401, 403, 407}:
                    error_type, remediation = "access_blocked", "Verify authorized source access."
                elif status_code in {408, 425, 500, 502, 503, 504}:
                    error_type, remediation = "transient_upstream_http", "Check upstream availability before retrying."
                elif status_code in {404, 410}:
                    error_type, remediation = "stale_board_identifier", "Verify the current official listing endpoint."
                elif 400 <= status_code < 500:
                    error_type, remediation = "adapter_protocol_failure", "Check the rejected request against the source contract."
            elif isinstance(exc, requests.Timeout):
                error_type = "request_timeout"
                remediation = "Check the timed-out source request before retrying."
            finalize_source_scan(
                scan_metadata,
                jobs_collected=int(scan_metadata.get("jobs_normalized") or 0),
                failed=True,
                failure_code=error_type,
                activation_state=target.source_activation,
                inventory_authority=target.inventory_authority,
            )
            return CompanyScanResult(
                target=target,
                status=status,
                error=str(exc),
                error_type=error_type,
                remediation=remediation,
                failure_diagnostic=(
                    observation.failure(scan_metadata, exc=exc, classification=error_type)
                    if observation else None
                ),
                **_completion_result_fields(scan_metadata),
            )
        except Exception as exc:
            scan_metadata = (
                adapter_exception_metadata(exc)
                or source_scan_metadata(adapter_session)
            )
            clear_source_scan_metadata(adapter_session)
            _observe_eightfold_enumeration(scan_metadata)
            scan_metadata["original_configured_url"] = _configured_source_url(target)
            finalize_source_scan(
                scan_metadata,
                jobs_collected=int(scan_metadata.get("jobs_normalized") or 0),
                failed=True,
                failure_code="unexpected_error",
                activation_state=target.source_activation,
                inventory_authority=target.inventory_authority,
            )
            return CompanyScanResult(
                target=target,
                status=CoverageStatus.FAILED_TECHNICAL,
                error=f"{exc.__class__.__name__}: {exc}",
                error_type="unexpected_error",
                remediation=(
                    "Inspect the adapter stack locally; the scanner contained "
                    "the failure to this company."
                ),
                failure_diagnostic=observation.failure(scan_metadata, exc=exc) if observation else None,
                **_completion_result_fields(scan_metadata),
            )
        finally:
            if self.workday_telemetry is not None and isinstance(adapter_session, WorkdayListingSession):
                adapter_session.acquisition_observer = None
                adapter_session.telemetry = adapter_session.telemetry_source = None
            if close_adapter_session and adapter_session is not None:
                close = getattr(adapter_session, "close", None)
                if callable(close):
                    try:
                        close()
                    except Exception:
                        # Session cleanup is source-local and cannot invalidate
                        # a completed result or abort aggregation.
                        pass

    @staticmethod
    def _mapped_brand_counts(jobs: Iterable[JobRecord]) -> dict[str, int]:
        counts: dict[str, int] = {}
        for job in jobs:
            for child_brand in job.child_brands:
                counts[child_brand] = counts.get(child_brand, 0) + 1
        return counts

    @staticmethod
    def _adapter_failure_details(error: str, target: Optional[CompanyTarget] = None) -> tuple[str, str]:
        """Classify adapter failures without changing their fail-closed contract."""
        lowered = error.casefold()
        static_diagnostics = {
            "access_blocked": (
                "The public source blocked bounded anonymous access; do not bypass its access controls.",
            ),
            "html_too_large": (
                "The bounded HTML prefix did not expose a trusted contract; use a smaller official structured source.",
            ),
            "unsupported_listing_contract": (
                "The HTTP response did not match a reviewed structured or HTML listing contract.",
            ),
            "identity_missing": (
                "A listing lacked a title or stable structured/canonical identity; do not synthesize one from presentation text.",
            ),
            "unproven_empty_collection": (
                "The HTTP 200 response did not prove a zero-job collection, so absence reconciliation remains blocked.",
            ),
            "structured_payload_malformed": (
                "A bounded structured payload was present but malformed or internally inconsistent.",
            ),
        }
        for code, (remediation,) in static_diagnostics.items():
            if f"static source {code}:" in lowered:
                return code, remediation
        if (
            ("candidate_sites=[none]" in lowered or "no_valid_candidate" in lowered)
            and re.search(r"\bhttp (404|422)\b", lowered)
        ):
            return (
                "source_unresolved",
                "The configured source is stale and bounded authoritative discovery found no identity-verified replacement.",
            )
        if (
            "official careers page did not link the configured" in lowered
            or "official careers page no longer links the configured" in lowered
        ):
            return (
                "probable_ats_migration",
                "The official careers page no longer corroborates the configured ATS identity; verify a replacement before migrating the registry.",
            )
        if re.search(r"\bhttp (404|410)\b", lowered):
            return (
                "stale_board_identifier",
                "Verify the current official career board or ATS and migrate the registry only with strong identity evidence.",
            )
        if target is not None and target.platform == "workday":
            if re.search(r"\bhttp (401|403|407)\b", lowered):
                return "access_blocked", "The Workday listing denied the request. Verify authorized access."
            if re.search(r"\bhttp 429\b", lowered):
                return "rate_limited", "Wait for normal rate-limit recovery."
        if (
            re.search(r"\bhttp (408|425|429|500|502|503|504)\b", lowered)
            or "transient upstream maintenance redirect" in lowered
        ):
            return (
                "transient_upstream_http",
                "Retry later; the bounded public source returned a transient HTTP failure.",
            )
        if re.search(r"\bhttp 202\b", lowered):
            return (
                "unexpected_upstream_http",
                "Retry later; the listing request was accepted but did not return the reviewed response contract.",
            )
        if (
            "official careers page" in lowered
            and re.search(r"\bhttp 403\b|blocked|captcha|challenge", lowered)
        ):
            return (
                "official_page_blocked",
                "The official careers page blocked bounded anonymous verification; retain the configured source until identity can be checked manually.",
            )
        if "blocked response" in lowered or "captcha" in lowered or "challenge" in lowered:
            return (
                "external_access_blocked",
                "The official public source blocked bounded anonymous access; do not bypass its access controls.",
            )
        if "response exceeded" in lowered or "byte limit" in lowered or "size bound" in lowered:
            return (
                "response_size_safety_rejection",
                "Find a narrower structured source; do not raise the global response limit.",
            )
        if "browser-rendered" in lowered and ("timeout" in lowered or "selector" in lowered):
            return (
                "browser_rendering_failure",
                "Verify the reviewed selector or migrate to a public structured source.",
            )
        from src.scraper.company_careers.adapters.successfactors_recovery_routing import is_reviewed
        if is_reviewed(target) and "sap successfactors table row length does not match its schema" in lowered:
            return (
                "adapter_schema_mismatch",
                "Inspect the observed SuccessFactors table columns and layout contract; preserve one-to-one header attribution.",
            )
        if any(token in lowered for token in ("listing window", "window contradicts", "unsupported continuation",
                                              "conflicts with the reported total")):
            return "adapter_schema_mismatch", "Inspect page width, offset and the reported total."
        if "identity mismatch" in lowered or "did not match" in lowered or "repeated stable" in lowered or "duplicate stable" in lowered:
            return (
                "validation_identity_mismatch",
                "Inspect listing/detail identifiers or pagination; preserve stable-ID validation.",
            )
        if "unsupported" in lowered:
            return (
                "unsupported_ats_variant",
                "Model and test the observed public ATS variant before enabling it.",
            )
        if "malformed" in lowered or "missing" in lowered or "unexpected content-type" in lowered:
            return (
                "adapter_schema_mismatch",
                "Inspect the upstream schema and add a bounded, fixture-backed contract if reusable.",
            )
        if re.search(r"\bhttp (400|401|405|409|415|422)\b", lowered):
            return (
                "adapter_protocol_failure",
                "Verify the bounded public request contract and source configuration without weakening identity validation.",
            )
        return (
            "adapter_error",
            "Inspect the adapter endpoint, request shape, and parser assumptions.",
        )

    def _mapped_coverage(
        self,
        results: Sequence[CompanyScanResult],
    ) -> list[dict[str, Any]]:
        by_parent: dict[str, CompanyScanResult] = {}
        for result in results:
            key = result.target.name.casefold()
            if key not in by_parent or result.target.source_scope == "default":
                by_parent[key] = result
        rows: list[dict[str, Any]] = []
        for mapping in self.parent_source_mappings:
            parent = by_parent.get(mapping.parent_company.casefold())
            mapped_jobs = (
                parent.mapped_child_brand_counts.get(mapping.child_company, 0)
                if parent is not None
                else 0
            )
            if parent is None:
                status = CoverageStatus.PARENT_SOURCE_NOT_CONFIGURED
                parent_scan_status = "not_scanned"
                fetched_count = 0
                error = None
                warning = "Canonical parent source is not present in this registry."
            elif parent.status == CoverageStatus.FAILED_TECHNICAL:
                status = CoverageStatus.PARENT_FAILED_TECHNICAL
                parent_scan_status = parent.status
                fetched_count = parent.fetched_count
                error = parent.error
                warning = "Mapping inherited the canonical parent's technical failure."
            else:
                status = (
                    CoverageStatus.COVERED_VIA_PARENT_SOURCE
                    if mapped_jobs
                    else CoverageStatus.MAPPED_NO_CURRENT_JOBS
                )
                parent_scan_status = parent.status
                fetched_count = parent.fetched_count
                error = None
                warning = "" if mapped_jobs else "Parent scan succeeded with zero exact mapped jobs."

            rows.append(
                {
                    "company": mapping.child_company,
                    "platform": mapping.canonical_source,
                    "status": status,
                    "fetched_count": fetched_count,
                    "matched_count": mapped_jobs,
                    "mapped_jobs": mapped_jobs,
                    "coverage_relationship": "parent_company_source",
                    "canonical_parent": mapping.parent_company,
                    "parent_source": mapping.canonical_source,
                    "parent_scan_status": parent_scan_status,
                    "mapping_enabled": mapping.enabled,
                    "match_field": mapping.match_field,
                    "match_type": mapping.match_type,
                    "accepted_values": list(mapping.exact_values),
                    "error": error,
                    "error_type": "inherited_parent_failure" if error else None,
                    "remediation": None,
                    "warnings": [warning] if warning else [],
                }
            )
        return rows

    def _filter_jobs(
        self,
        jobs: List[JobRecord],
        keywords: Optional[str],
        locations: Optional[Iterable[str]],
        *,
        job_filter: Optional[JobFilterFn] = None,
        location_filter: Optional[LocationFilterFn] = None,
    ) -> tuple[List[JobRecord], dict[str, int]]:
        matched_jobs: List[JobRecord] = []
        exclusion_counts: dict[str, int] = {}

        for job in jobs:
            exclusion_reason = (
                job_filter(job)
                if job_filter is not None
                else (None if self._keyword_matches(job, keywords) else "keyword")
            )
            if exclusion_reason:
                exclusion_counts[exclusion_reason] = (
                    exclusion_counts.get(exclusion_reason, 0) + 1
                )
                continue
            location_exclusion = (
                location_filter(job)
                if location_filter is not None
                else (None if self._location_matches(job, locations) else "location")
            )
            if location_exclusion:
                exclusion_counts[location_exclusion] = (
                    exclusion_counts.get(location_exclusion, 0) + 1
                )
                continue
            matched_jobs.append(job)

        return matched_jobs, exclusion_counts

    def _keyword_matches(self, job: JobRecord, keywords: Optional[str]) -> bool:
        if not keywords:
            return True

        return is_relevant_job(job, keywords=keywords)

    def _location_matches(self, job: JobRecord, locations: Optional[Iterable[str]]) -> bool:
        requested = [loc.strip().lower() for loc in (locations or []) if loc and loc.strip()]
        if not requested:
            return True
        if not job.location:
            return True

        job_location = job.location.lower()
        return any(location in job_location or job_location in location for location in requested)

    def _dedupe(self, jobs: List[JobRecord]) -> List[JobRecord]:
        seen: set[tuple[str, str, str]] = set()
        unique_jobs: List[JobRecord] = []
        for job in jobs:
            source_identity = (job.source or job.company).strip().casefold()
            stable_id = job.job_id.strip()
            if stable_id:
                key = ("id", source_identity, stable_id)
            elif job.url.strip():
                key = ("url", source_identity, job.url.split("#", 1)[0].rstrip("/"))
            else:
                key = (
                    "fallback",
                    source_identity,
                    f"{job.title.casefold()}\x1f{job.location.casefold()}",
                )
            if key in seen:
                continue
            seen.add(key)
            unique_jobs.append(job)
        return unique_jobs


def _configured_source_url(target: CompanyTarget) -> Optional[str]:
    for value in (
        target.endpoint_url,
        target.search_url,
        target.listing_url,
        target.careers_url,
    ):
        if str(value or "").strip():
            return str(value).strip()
    return None
