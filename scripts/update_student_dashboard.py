#!/usr/bin/env python3
"""Scan student roles once, persist them, and publish the opt-in dashboard."""

from __future__ import annotations

import argparse
import hashlib
import os
import sys
import time
import uuid
from datetime import datetime, timezone
from functools import partial
from pathlib import Path
from typing import Any


REPOSITORY_ROOT = Path(__file__).resolve().parents[1]
if str(REPOSITORY_ROOT) not in sys.path:
    sys.path.insert(0, str(REPOSITORY_ROOT))

from src.integrations.dashboard_sync_recovery import (
    FORMAT_VERSION,
    STAGE_SCHEMA_VERSION,
    DashboardSyncRecovery,
    SyncRecoveryError,
)
from src.integrations.google_sheets_publisher import GoogleSheetsPublisher
from src.integrations.supabase_job_store import SupabaseJobStore
from src.scraper.company_careers.freshness import (
    DEFAULT_FRESHNESS_CONFIG_PATH,
    FreshnessRuntime,
    empty_freshness_state,
    load_freshness_config,
    parse_reference_time,
)
from src.scraper.company_careers.registry import load_target_companies
from src.scraper.company_careers.candidate_profile import (
    DEFAULT_CANDIDATE_PROFILE_PATH,
    CandidateProfile,
    load_candidate_profile,
)
from src.scraper.company_careers.scanner import CompanyCareersScanner
from src.scraper.company_careers.workday_admission import (
    DASHBOARD_WORKDAY_DEADLINE_SECONDS, WorkdayAdmissionProfile,
)
from src.scraper.company_careers.workday_lane import WorkdayLane
from src.scraper.company_careers import workday_resumption
from src.scraper.company_careers.workday_telemetry import WorkdayTelemetry, authoritative_coverage
from src.scraper.company_careers.workday_throttle import WorkdayThrottle
from src.scraper.company_careers.source_cooldown import cooldown_active, reconcile_source_health, source_health_key
from src.scraper.company_careers.student_roles import (
    build_student_job_filter,
    build_student_search_diagnostics,
    build_student_location_filter,
    configure_student_targets,
    rank_student_jobs,
    student_search_query,
    student_search_terms,
    write_student_ranked_jobs_artifacts,
)
from src.utils.job_search_pipeline import JobSearchPipeline
from scripts.public_ci_report import PublicCIReporter


DEFAULT_LOCATIONS = ["Canada", "United States", "Remote"]
DEFAULT_MAX_JOBS = None


def configure_console() -> None:
    """Prevent upstream output from failing on legacy Windows code pages."""
    for stream in (sys.stdout, sys.stderr):
        reconfigure = getattr(stream, "reconfigure", None)
        if reconfigure is not None:
            reconfigure(errors="replace")


def positive_integer(value: str) -> int:
    parsed = int(value)
    if parsed < 1:
        raise argparse.ArgumentTypeError("must be at least 1")
    return parsed


def parse_args(argv: list[str] | None = None) -> argparse.Namespace:
    parser = argparse.ArgumentParser(
        description="Update the student-job Supabase and Google Sheets dashboard.",
        formatter_class=argparse.ArgumentDefaultsHelpFormatter,
    )
    parser.add_argument(
        "--locations",
        nargs="+",
        default=DEFAULT_LOCATIONS,
        help="Locations retained by the existing student location matcher",
    )
    parser.add_argument(
        "--max-jobs",
        type=positive_integer,
        default=DEFAULT_MAX_JOBS,
        help="Optional maximum retained jobs per company (default keeps every eligible role)",
    )
    parser.add_argument(
        "--include-new-grad",
        action="store_true",
        help="Deprecated compatibility flag; new-grad roles remain excluded",
    )
    parser.add_argument(
        "--candidate-profile",
        default=DEFAULT_CANDIDATE_PROFILE_PATH,
        help="Candidate-preference YAML applied after role relevance",
    )
    parser.add_argument(
        "--no-candidate-profile",
        action="store_const",
        const=None,
        dest="candidate_profile",
        help="Disable candidate preferences and preserve legacy ranking",
    )
    parser.add_argument(
        "--freshness-config",
        default=DEFAULT_FRESHNESS_CONFIG_PATH,
        help="Freshness/lifecycle YAML applied before final ranking",
    )
    parser.add_argument(
        "--no-freshness",
        action="store_const",
        const=None,
        dest="freshness_config",
        help="Disable Freshness v1 and preserve the previous ranking path",
    )
    parser.add_argument(
        "--as-of",
        type=parse_reference_time,
        help="Deterministic ISO-8601 reference time for replay/testing",
    )
    parser.add_argument(
        "--audit",
        action="store_true",
        help="Run the live scan and diagnostics with Supabase, Sheets, and SQLite disabled",
    )
    parser.add_argument(
        "--dry-run",
        action="store_true",
        help="Print the plan without scanning or calling external services",
    )
    parser.add_argument(
        "--skip-sheets",
        action="store_true",
        help="Update Supabase without publishing Google Sheets",
    )
    recovery = parser.add_mutually_exclusive_group()
    recovery.add_argument("--durable-sync", action="store_true",
                          help="Freeze synchronization inputs in the private recovery journal")
    recovery.add_argument("--resume-sync", type=uuid.UUID, metavar="SCAN_ID",
                          help="Resume a sealed synchronization and publication without acquisition")
    args = parser.parse_args(argv)
    if (args.durable_sync or args.resume_sync) and (args.audit or args.dry_run):
        parser.error("Synchronization recovery requires a persistence run")
    if args.resume_sync and args.as_of:
        parser.error("Synchronization recovery uses the original observation time")
    return args


def print_plan(args: argparse.Namespace, company_count: int) -> None:
    print("Student dashboard update")
    print("  Job type: internship")
    print("  Experience level: entry")
    print(f"  Locations: {', '.join(args.locations)}")
    print("  Scraper: company_careers")
    print(f"  Maximum jobs per company: {args.max_jobs or 'unlimited'}")
    print("  Include new-grad roles: no")
    print(f"  Title terms: {', '.join(student_search_terms(args.include_new_grad))}")
    print(f"  Configured companies: {company_count}")
    print(f"  Candidate profile: {args.candidate_profile or 'disabled'}")
    print(f"  Freshness: {args.freshness_config or 'disabled'}")
    if args.freshness_config:
        print("  Lifecycle state: Supabase tracked_jobs")
    if args.as_of:
        print(f"  Reference time: {args.as_of.isoformat()}")
    external_disabled = args.dry_run or args.audit
    print(f"  Supabase: {'disabled (read-only)' if external_disabled else 'enabled'}")
    sheets_status = (
        "disabled (--skip-sheets)"
        if args.skip_sheets
        else "disabled (read-only)" if external_disabled else "enabled"
    )
    print(f"  Google Sheets: {sheets_status}")
    print("  SQLite writes: disabled")


def print_required_environment(*, skip_sheets: bool) -> None:
    print("\nRequired environment variables")
    print("  SUPABASE_URL")
    print("  SUPABASE_SERVICE_ROLE_KEY")
    print("  CLOSE_AFTER_MISSING_RUNS (legacy --no-freshness path only)")
    if skip_sheets:
        print("  Google Sheets variables: not required with --skip-sheets")
    else:
        print("  GOOGLE_SHEET_ID")
        print("  GOOGLE_CREDENTIALS_PATH")
        print("  NEW_JOB_WINDOW_DAYS (optional; default 7)")


def build_pipeline(
    args: argparse.Namespace,
    targets: list[Any],
    candidate_profile: CandidateProfile | None,
    freshness_runtime: FreshnessRuntime | None = None,
    as_of: datetime | None = None,
    source_health: dict[str, dict[str, Any]] | None = None,
    result_observer: Any = None,
    workday_telemetry: WorkdayTelemetry | None = None,
    workday_lane: WorkdayLane | None = None,
    dashboard_deadline: float | None = None,
) -> JobSearchPipeline:
    identity_gate = (
        not (args.audit or args.dry_run)
        and os.environ.get("PING_WORKDAY_RECOVERY_IDENTITY_GATE") == "true"
    )
    approval = workday_resumption.REVIEWED_BOARD
    throttle = WorkdayThrottle()
    if os.environ.get("PING_WORKDAY_POST_PAUSE_TRIAL") == "true":
        if (
            identity_gate and workday_lane is None and dashboard_deadline is not None
            and args.as_of is None and os.environ.get("GITHUB_EVENT_NAME") == "schedule"
            and os.environ.get("PING_WORKDAY_ADAPTIVE_SCHEDULER") != "true"
            and approval is not None
        ):
            throttle = workday_resumption.ResumptionThrottle(approval, dashboard_deadline)
        else:
            workday_resumption.report_not_evaluated(workday_telemetry)
    scanner = CompanyCareersScanner(
        session_factory=throttle.session,
        targets=targets,
        cooldown_states=source_health,
        as_of=as_of,
        result_observer=result_observer,
        workday_telemetry=workday_telemetry,
        workday_lane=workday_lane,
        workday_recovery_identity_gate=identity_gate,
    )
    return JobSearchPipeline(
        keywords=student_search_query(args.include_new_grad),
        locations=args.locations,
        job_type="internship",
        experience_level="entry",
        max_jobs_per_site=args.max_jobs,
        scrapers=["company_careers"],
        use_database=False,
        company_careers_scanner=scanner,
        company_careers_job_filter=build_student_job_filter(
            include_new_grad=args.include_new_grad,
            candidate_profile=candidate_profile,
        ),
        company_careers_location_filter=build_student_location_filter(
            locations=args.locations,
            allow_international=bool(
                candidate_profile and candidate_profile.allows_international
            ),
        ),
        company_careers_ranked_writer=partial(
            write_student_ranked_jobs_artifacts,
            include_new_grad=args.include_new_grad,
            candidate_profile=candidate_profile,
            freshness_by_key=(
                freshness_runtime.annotations if freshness_runtime else None
            ),
            retention_policy=(
                freshness_runtime.config.retention if freshness_runtime else None
            ),
            now=as_of,
        ),
        company_careers_report_processor=(
            freshness_runtime.process_report if freshness_runtime else None
        ),
        company_careers_diagnostics_builder=partial(
            build_student_search_diagnostics,
            candidate_profile=candidate_profile,
        ),
    )


def _recovery_identity(args: argparse.Namespace) -> dict[str, Any]:
    revision = os.environ.get("GITHUB_SHA", "")
    if len(revision) != 40 or any(char not in "0123456789abcdef" for char in revision):
        raise SyncRecoveryError("Private synchronization recovery requires the exact checkout revision")
    paths = [
        REPOSITORY_ROOT / "config" / name for name in (
            "target_companies.yaml", "company_careers_reliability_repairs_v1.yaml",
            "company_parent_source_mappings.yaml", "company_industries.yaml",
        )
    ]
    configuration = {path.name: hashlib.sha256(path.read_bytes()).hexdigest() for path in paths}
    for name in ("candidate_profile", "freshness_config"):
        if path := getattr(args, name):
            configuration[name] = hashlib.sha256(Path(path).read_bytes()).hexdigest()
    return {
        "revision": revision,
        "config_sha256": configuration,
        "candidate_profile": bool(args.candidate_profile),
        "freshness": bool(args.freshness_config),
        "locations": args.locations,
        "include_new_grad": args.include_new_grad,
        "max_jobs": args.max_jobs,
        "skip_sheets": args.skip_sheets,
        "new_job_window_days": os.environ.get("NEW_JOB_WINDOW_DAYS"),
        "workday_flags": {
            name: os.environ.get(name) for name in (
                "PING_WORKDAY_ADAPTIVE_SCHEDULER", "PING_WORKDAY_RECOVERY_IDENTITY_GATE",
            )
        },
        "sheet_sha256": (
            hashlib.sha256(os.environ.get("GOOGLE_SHEET_ID", "").encode()).hexdigest()
            if not args.skip_sheets else None
        ),
    }


def _publication_inputs(report: Any, updated_health: list[dict[str, Any]]) -> dict[str, Any]:
    columns = {"name", "company", "platform", "enabled", "status",
               "coverage_relationship", "canonical_parent", "mapped_jobs"}
    return {
        "source_health": updated_health,
        "companies": [{key: value for key, value in item.items() if key in columns}
                      for item in report.coverage()],
        "statuses": {result.target.name: result.status for result in report.results},
        "coverage": {key: report.original_coverage.get(key) for key in (
            "mapped_child_brands_covered", "total_original_companies_covered",
        )},
    }


def run_update(args: argparse.Namespace) -> int:
    run_started = time.monotonic()
    reporter = PublicCIReporter.from_environment()
    with reporter.stage("configuration"):
        workday_lane = None
        if not (args.audit or args.dry_run or args.resume_sync) and os.environ.get("PING_WORKDAY_ADAPTIVE_SCHEDULER") == "true":
            path = os.environ.get("PING_WORKDAY_REVIEWED_PROFILE")
            if not path:
                raise ValueError("The adaptive Workday lane requires a reviewed telemetry profile")
            workday_lane = WorkdayLane(
                WorkdayAdmissionProfile.load_reviewed(Path(path)),
                dashboard_deadline=run_started + DASHBOARD_WORKDAY_DEADLINE_SECONDS,
            )
        candidate_profile = (
            load_candidate_profile(args.candidate_profile)
            if args.candidate_profile else None
        )
        freshness_config = (
            load_freshness_config(args.freshness_config)
            if args.freshness_config else None
        )
        targets = configure_student_targets(
            load_target_companies(apply_reliability_repairs=True),
            include_new_grad=args.include_new_grad,
        )
    reporter.run_start(len(targets))
    print_plan(args, len(targets))

    if args.dry_run:
        print_required_environment(skip_sheets=args.skip_sheets)
        print("\nNo scan, artifacts, SQLite writes, Supabase calls, or Google calls were made.")
        return 0

    as_of = args.as_of or datetime.now(timezone.utc)
    if args.audit:
        freshness_runtime = (
            FreshnessRuntime(
                config=freshness_config,
                previous_state=empty_freshness_state(),
                as_of=as_of,
                first_seen_basis="audit_reference_time",
            )
            if freshness_config is not None else None
        )
        pipeline = build_pipeline(
            args,
            targets,
            candidate_profile,
            freshness_runtime,
            as_of,
            result_observer=reporter.company_result,
        )
        with reporter.stage("company_scanning"):
            pipeline.search_jobs()
        summary = pipeline.company_careers_summary
        if summary is None:
            raise RuntimeError("The company-careers pipeline did not expose its scan summary")
        print_audit_summary(summary)
        return 0

    started_at = as_of
    with reporter.stage("supabase_initialization"):
        job_store = SupabaseJobStore.from_env(
            now_factory=lambda: as_of,
            close_after_missing_runs=(
                freshness_config.removal.consecutive_complete_scans
                if freshness_config is not None else None
            ),
            retention_policy=(freshness_config.retention if freshness_config else None),
        )
        job_store.validate_setup()
    journal = None
    if args.durable_sync or args.resume_sync:
        identity = _recovery_identity(args)
        journal = DashboardSyncRecovery(job_store.client)
        if args.resume_sync:
            scan_id = str(args.resume_sync)
            snapshot = journal.load(scan_id, identity=identity)
            try:
                as_of = datetime.fromisoformat(snapshot["plan"]["scan"]["completed_at"])
                publisher = _initialize_publisher(args, reporter, as_of)
                with reporter.stage("supabase_synchronization"):
                    result = job_store.execute_sync_plan(snapshot["plan"], reconcile_receipts=True)
                _emit_sync_summary(reporter, result)
                publication = snapshot["publication"]
                with reporter.stage("source_health_persistence"):
                    job_store.persist_source_health(publication["source_health"])
                _publish_dashboard(
                    publisher, job_store, reporter, freshness_config, run_started,
                    datetime.fromisoformat(snapshot["plan"]["scan"]["started_at"]), publication,
                )
                journal.complete(scan_id)
            except Exception as exc:
                journal.release_after_error(scan_id, exc)
                raise
            reporter.emit("run_summary", runtime_seconds=round(time.monotonic() - run_started, 3))
            return 0
        journal.ensure_idle()
    with reporter.stage("lifecycle_state_retrieval"):
        source_health = job_store.fetch_source_health()
        previous_state = (
            job_store.fetch_lifecycle_state()
            if freshness_config is not None else None
        )
    freshness_runtime = (
        FreshnessRuntime(
            config=freshness_config,
            previous_state=previous_state,
            as_of=as_of,
        )
        if freshness_config is not None else None
    )
    publisher = _initialize_publisher(args, reporter, as_of)
    telemetry = WorkdayTelemetry(reporter.emit) if reporter.enabled else None
    pipeline = build_pipeline(
        args,
        targets,
        candidate_profile,
        freshness_runtime,
        as_of,
        source_health,
        result_observer=reporter.company_result,
        workday_telemetry=telemetry,
        workday_lane=workday_lane,
        dashboard_deadline=run_started + DASHBOARD_WORKDAY_DEADLINE_SECONDS,
    )

    discovery_window_days = publisher.new_job_window_days if publisher is not None else None
    sealed_scan_id = None
    publication = None

    def freeze(plan: dict[str, Any]) -> None:
        nonlocal sealed_scan_id
        journal.freeze({
            "format_version": FORMAT_VERSION,
            "stage_schema_version": STAGE_SCHEMA_VERSION,
            "identity": identity,
            "plan": plan,
            "publication": publication,
        }, workflow_run=os.environ.get("GITHUB_RUN_ID", ""))
        sealed_scan_id = plan["scan_id"]

    try:
        scan_started = time.monotonic()
        report = None
        try:
            with reporter.stage("company_scanning"):
                pipeline.search_jobs()
                report = pipeline.company_careers_report
                summary = pipeline.company_careers_summary
                if report is None or summary is None:
                    raise RuntimeError("The company-careers pipeline did not expose its scan report")
        finally:
            if telemetry is not None:
                try:
                    acquisition = telemetry.acquisition_summary(
                        finished=pipeline.company_careers_report is not None,
                    )
                    if acquisition is not None:
                        reporter.emit("acquisition_summary", **acquisition)
                except Exception:
                    # A reporting failure cannot interrupt job or health persistence.
                    pass
        for result in report.results:
            reporter.company_result(result)
        health = summary.get("scan_health_counts") or report.source_health_summary()
        reporter.emit(
            "scan_summary",
            configured_companies=len(targets),
            attempted_companies=len(report.results),
            complete_companies=int(health.get("complete", 0)),
            incomplete_companies=int(health.get("incomplete", 0)),
            failed_companies=int(health.get("failed", 0)),
            jobs_fetched=int(summary.get("jobs_fetched", 0)),
            normalized_jobs=int(summary.get("normalized_jobs", len(report.normalized_jobs))),
            retained_jobs=int(summary.get("jobs_retained", len(report.jobs))),
            coverage_health=str(health.get("coverage_health", "unknown")),
            scan_runtime_seconds=float(
                summary.get("scan_runtime_seconds", time.monotonic() - scan_started)
            ),
        )
        if reporter.enabled:
            try:
                reporter.emit(
                    "authoritative_coverage",
                    **authoritative_coverage(targets, report.results, source_health, as_of=as_of),
                )
            except Exception:
                # Coverage reporting must stay independent of synchronization.
                pass
        with reporter.stage("job_ranking"):
            ranked_jobs = rank_student_jobs(
                report.jobs,
                include_new_grad=args.include_new_grad,
                locations=args.locations,
                candidate_profile=candidate_profile,
                freshness_by_key=(
                    freshness_runtime.annotations if freshness_runtime else None
                ),
                retention_policy=(
                    freshness_config.retention if freshness_config else None
                ),
                now=as_of,
                discovery_window_days=discovery_window_days,
            )
        summary["final_ranked_jobs"] = len(ranked_jobs)
        reporter.emit("ranking_summary", final_ranked_jobs=len(ranked_jobs))
        successful_companies = [
            result.target.name
            for result in report.results
            if result.authoritative_for_absence and result.target.source_scope == "default"
        ]
        if journal is not None:
            updated_health = reconcile_source_health(report.results, source_health, as_of=as_of)
            publication = _publication_inputs(report, updated_health)
        with reporter.stage("supabase_synchronization"):
            sync_result = job_store.sync_student_jobs(
                ranked_jobs,
                discovery_window_days=discovery_window_days,
                successful_companies=successful_companies,
                started_at=started_at,
                companies_checked=summary["companies_checked"],
                jobs_fetched=summary["jobs_fetched"],
                lifecycle_jobs=(
                    freshness_runtime.lifecycle_jobs(report.normalized_jobs)
                    if freshness_runtime else None
                ),
                successful_source_scopes=report.authoritative_source_scopes(),
                protected_source_keys_by_scope=report.protected_source_keys_by_scope(),
                exclusion_counts=summary["exclusion_counts"],
                coverage_report_path=summary["coverage_report_path"],
                ranked_artifact_path=summary["ranked_results_path"],
                normalized_jobs=summary.get("normalized_jobs", len(report.normalized_jobs)),
                source_summary=summary.get("scan_health_counts", {}),
                scan_runtime_seconds=summary.get("scan_runtime_seconds"),
                **({"freeze": freeze} if journal is not None else {}),
            )
        _emit_sync_summary(reporter, sync_result)
        with reporter.stage("source_health_persistence"):
            if publication is None:
                updated_health = reconcile_source_health(report.results, source_health, as_of=as_of)
            job_store.persist_source_health(updated_health)
        if reporter.enabled:
            effective_health = {**source_health, **{row["source_key"]: row for row in updated_health}}
            for result in report.results:
                state = effective_health.get(source_health_key(result.target))
                if cooldown_active(state, as_of=as_of):
                    reporter.emit(
                        "source_cooldown", name=result.target.name,
                        cooldown_until=state["cooldown_until"],
                        consecutive_transient_failures=state["consecutive_transient_failures"],
                    )
    except Exception as exc:
        if sealed_scan_id:
            journal.release_after_error(sealed_scan_id, exc)
        else:
            _record_failed_scan(job_store, pipeline, started_at, exc)
        raise

    if publication is None:
        publication = {
            "companies": report.coverage(),
            "statuses": {result.target.name: result.status for result in report.results},
            "coverage": report.original_coverage,
        }
    try:
        sheet_counts = _publish_dashboard(
            publisher, job_store, reporter, freshness_config, run_started, started_at, publication,
        )
        if sealed_scan_id:
            journal.complete(sealed_scan_id)
    except Exception as exc:
        if sealed_scan_id:
            journal.release_after_error(sealed_scan_id, exc)
        raise

    runtime_seconds = round(time.monotonic() - run_started, 3)
    reporter.emit("run_summary", runtime_seconds=runtime_seconds)
    print_summary(
        summary,
        sync_result,
        sheet_counts,
        skip_sheets=args.skip_sheets,
        runtime_seconds=runtime_seconds,
    )
    return 0


def _initialize_publisher(args: argparse.Namespace, reporter: PublicCIReporter,
                          as_of: datetime) -> GoogleSheetsPublisher | None:
    if args.skip_sheets:
        reporter.skipped_stage("google_sheets_initialization")
        return None
    with reporter.stage("google_sheets_initialization"):
        return GoogleSheetsPublisher.from_env(now_factory=lambda: as_of)


def _emit_sync_summary(reporter: PublicCIReporter, result: Any) -> None:
    reporter.emit(
        "sync_summary",
        inserted=int(result.inserted),
        updated=int(result.updated),
        unchanged=int(result.unchanged),
        missing_incremented=int(result.missing_incremented),
        closed=int(result.closed),
    )


def _publish_dashboard(publisher: GoogleSheetsPublisher | None, job_store: SupabaseJobStore,
                       reporter: PublicCIReporter, freshness_config: Any, run_started: float,
                       started_at: datetime, publication: dict[str, Any]) -> dict[str, int] | None:
    discovery_window_days = publisher.new_job_window_days if publisher is not None else None
    sheet_counts: dict[str, int] | None = None
    if publisher is not None:
        try:
            with reporter.stage("dashboard_data_retrieval"):
                dashboard_data = job_store.fetch_dashboard_data(
                    freshness_config=freshness_config,
                    discovery_window_days=discovery_window_days,
                )
            sheet_scan_run = _publication_preview(
                dashboard_data.latest_scan,
                status="publishing",
                runtime_seconds=time.monotonic() - run_started,
            )
            with reporter.stage("google_sheets_publication"):
                sheet_counts = publisher.publish(
                    active_jobs=dashboard_data.active_jobs,
                    scan_run=sheet_scan_run,
                    companies=publication["companies"],
                    company_statuses=publication["statuses"],
                    coverage_summary=publication["coverage"],
                    freshness_config=freshness_config,
                )
            reporter.emit(
                "sheets_summary",
                new_jobs=int(sheet_counts.get("new_jobs", 0)),
                active_jobs=int(sheet_counts.get("active_jobs", 0)),
                companies=int(sheet_counts.get("companies", 0)),
            )
            with reporter.stage("publication_status_persistence"):
                job_store.record_publication_result(
                    started_at=started_at,
                    status="published",
                    success=True,
                    runtime_seconds=time.monotonic() - run_started,
                )
        except Exception as exc:
            try:
                job_store.record_publication_result(
                    started_at=started_at,
                    status="failed",
                    success=False,
                    runtime_seconds=time.monotonic() - run_started,
                    error_message=f"{exc.__class__.__name__}: {exc}",
                )
            except Exception as record_exc:
                if hasattr(exc, "add_note"):
                    exc.add_note(
                        "Publication failure status could not be persisted safely: "
                        f"{record_exc}"
                    )
            raise
    else:
        reporter.skipped_stage("dashboard_data_retrieval")
        reporter.skipped_stage("google_sheets_publication")
        with reporter.stage("publication_status_persistence"):
            job_store.record_publication_result(
                started_at=started_at,
                status="skipped",
                success=True,
                runtime_seconds=time.monotonic() - run_started,
            )

    return sheet_counts


def _publication_preview(
    scan_run: dict[str, Any] | None,
    *,
    status: str,
    runtime_seconds: float,
) -> dict[str, Any]:
    values = dict(scan_run or {})
    diagnostics = dict(values.get("diagnostics") or {})
    diagnostics.update(
        {
            "scan_success": True,
            "publication_status": status,
            "runtime_seconds": round(runtime_seconds, 3),
        }
    )
    values["diagnostics"] = diagnostics
    return values


def _record_failed_scan(
    job_store: SupabaseJobStore,
    pipeline: JobSearchPipeline,
    started_at: datetime,
    exc: Exception,
) -> None:
    summary = pipeline.company_careers_summary or {}
    try:
        job_store.record_failed_scan(
            started_at=started_at,
            error_message=f"{exc.__class__.__name__}: {exc}",
            companies_checked=summary.get("companies_checked", 0),
            jobs_fetched=summary.get("jobs_fetched", 0),
            jobs_retained=summary.get("jobs_retained", 0),
            exclusion_counts=summary.get("exclusion_counts", {}),
            coverage_report_path=summary.get("coverage_report_path"),
            ranked_artifact_path=summary.get("ranked_results_path"),
        )
    except Exception:
        pass


def print_summary(
    summary: dict[str, Any],
    sync_result: Any,
    sheet_counts: dict[str, int] | None,
    *,
    skip_sheets: bool,
    runtime_seconds: float,
) -> None:
    exclusions = summary["exclusion_counts"]
    print("\nDashboard update summary")
    print(f"  Companies checked: {summary['companies_checked']}")
    print(f"  Canonical sources checked: {summary.get('canonical_sources_checked', summary['companies_checked'])}")
    print(f"  Mapped child brands covered: {summary.get('mapped_child_brands_covered', 0)}")
    print(
        "  Original companies covered: "
        f"{summary.get('total_original_companies_covered', 0)}/"
        f"{summary.get('original_list_total', 0)}"
    )
    print(f"  Jobs fetched: {summary['jobs_fetched']}")
    print(f"  Normalized jobs: {summary.get('normalized_jobs', summary['jobs_fetched'])}")
    print(f"  Jobs retained: {summary['jobs_retained']}")
    print(f"  Eligible/student jobs: {summary.get('eligible_student_jobs', summary['jobs_retained'])}")
    print(f"  Final ranked jobs: {summary.get('final_ranked_jobs', summary['jobs_retained'])}")
    health = summary.get("scan_health_counts", {})
    coverage_health = health.get("coverage_health", "unknown")
    print(f"  Process status: {health.get('process_status', 'succeeded')}")
    print(f"  Coverage health: {coverage_health}")
    print(f"  Sources attempted: {summary['companies_checked']}")
    print(f"  Complete sources: {health.get('complete', 0)}")
    print(f"  Incomplete sources: {health.get('incomplete', 0)}")
    print(f"  Failed sources: {health.get('failed', 0)}")
    if coverage_health != "healthy" and os.environ.get("GITHUB_ACTIONS") == "true":
        print(
            "::warning title=Ping source coverage degraded::"
            f"coverage_health={coverage_health}, complete={health.get('complete', 0)}, "
            f"incomplete={health.get('incomplete', 0)}, failed={health.get('failed', 0)}"
        )
    step_summary = os.environ.get("GITHUB_STEP_SUMMARY")
    if step_summary:
        with Path(step_summary).open("a", encoding="utf-8") as summary_file:
            summary_file.write(
                "## Ping source coverage\n\n"
                f"- Process result: success\n"
                f"- Coverage health: **{coverage_health}**\n"
                f"- Complete: {health.get('complete', 0)}\n"
                f"- Incomplete: {health.get('incomplete', 0)}\n"
                f"- Failed: {health.get('failed', 0)}\n\n"
            )
    print(f"  Exclusion counts: {exclusions}")
    print(f"  Supabase inserts: {sync_result.inserted}")
    print(f"  Supabase updates: {sync_result.updated}")
    print(f"  Supabase unchanged: {sync_result.unchanged}")
    print(f"  Missing counts advanced: {sync_result.missing_incremented}")
    print(f"  Closed jobs counted across synced scopes: {sync_result.closed}")
    print(f"  Coverage report path: {summary['coverage_report_path']}")
    print(f"  Ranked-results path: {summary['ranked_results_path']}")
    freshness = summary.get("freshness")
    if freshness:
        print(f"  Freshness new/fresh: {freshness['new']}/{freshness['fresh']}")
        print(
            "  Possibly missing/removed: "
            f"{freshness['possibly_missing']}/{freshness['removed']}"
        )
        print(
            "  Apply now/high urgency: "
            f"{freshness['urgency_apply_now']}/{freshness['urgency_high']}"
        )
        print("  Lifecycle state: Supabase tracked_jobs")
    if skip_sheets:
        print("  Google Sheets: skipped")
    elif sheet_counts is not None:
        print("  Google Sheets: published")
        print(f"  New Jobs rows: {sheet_counts['new_jobs']}")
        print(f"  Active Jobs rows: {sheet_counts['active_jobs']}")
        print(f"  Companies rows: {sheet_counts['companies']}")
    print(f"  Runtime seconds: {runtime_seconds}")


def print_audit_summary(summary: dict[str, Any]) -> None:
    diagnostics = summary.get("diagnostics") or {}
    print("\nRead-only search audit")
    print("  Supabase: disabled")
    print("  Google Sheets: disabled")
    print("  SQLite: disabled")
    print(f"  Total normalized jobs: {diagnostics.get('total_normalized_jobs', 0)}")
    print(f"  Source health: {summary.get('scan_health_counts', {})}")
    print(f"  Before retained jobs: {diagnostics.get('before_retained_jobs', 0)}")
    print(f"  After retained jobs: {diagnostics.get('after_retained_jobs', 0)}")
    print(f"  Exclusions by reason: {diagnostics.get('exclusions_by_reason', {})}")
    print(
        "  Newly accepted by rule: "
        f"{diagnostics.get('newly_accepted_jobs_by_matching_rule', {})}"
    )
    print(f"  Location distribution: {diagnostics.get('location_distribution', {})}")
    print(f"  Title-signal distribution: {diagnostics.get('title_signal_distribution', {})}")
    print(f"  Season distribution: {diagnostics.get('season_distribution', {})}")
    freshness = summary.get("freshness")
    if freshness:
        print(
            "  Freshness new/fresh/normal/aging/stale: "
            f"{freshness['new']}/{freshness['fresh']}/{freshness['normal']}/"
            f"{freshness['aging']}/{freshness['stale']}"
        )
        print(
            "  Lifecycle/date parse errors: "
            f"{summary.get('date_parse_error_count', len(summary.get('date_parse_failures', [])))}"
        )
        print(
            "  Lifecycle/date diagnostics: "
            f"{summary.get('date_diagnostic_counts', {})}"
        )
        print("  Lifecycle state: evaluated but not changed (audit)")
    removed = diagnostics.get("graduate_only_roles_removed", [])
    ambiguous = diagnostics.get("ambiguous_roles_retained", [])
    false_positive_samples = diagnostics.get("false_positive_review_samples", [])
    print(f"  Graduate-only roles removed: {len(removed)}")
    for item in removed:
        print(
            f"    - {item['company']} | {item['title']} | {item['education_reason']} | "
            f"evidence: {item['education_evidence']}"
        )
    print(f"  Ambiguous roles retained for review: {len(ambiguous)}")
    for item in ambiguous:
        print(
            f"    - {item['company']} | {item['title']} | {item['education_reason']} | "
            f"evidence: {item['education_evidence']}"
        )
    print(f"  False-positive review samples: {len(false_positive_samples)}")
    for item in false_positive_samples:
        print(
            f"    - {item['company']} | {item['title']} | "
            f"{item['education_eligibility']} | {item['education_reason']} | "
            f"evidence: {item['education_evidence']}"
        )
    print(f"  Diagnostics path: {summary.get('diagnostics_path')}")


def main(argv: list[str] | None = None) -> int:
    configure_console()
    args = parse_args(argv)
    try:
        return run_update(args)
    except Exception as exc:
        print(f"[ERROR] Dashboard update failed: {exc.__class__.__name__}: {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
