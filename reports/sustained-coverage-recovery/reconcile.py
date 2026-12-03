"""Reconcile archived GitHub Actions logs with the run #440 registry offline."""

import argparse
from collections import Counter, defaultdict
import csv
from hashlib import sha256
import json
from math import ceil
from pathlib import Path
import re
import subprocess
import sys
import tempfile
from unittest.mock import patch
from zipfile import ZipFile

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT))

from src.scraper.company_careers import registry
from src.scraper.company_careers.adapters import workday
from src.scraper.company_careers.source_cooldown import source_health_key
from src.scraper.company_careers.student_roles import configure_student_targets
from src.scraper.company_careers.workday_admission import _verified
from src.scraper.company_careers.workday_telemetry import WorkdayTelemetry

COMPANY = re.compile(
    r"Ping report: Company (.+?): status=(\w+), jobs_fetched=(\d+), "
    r"jobs_retained=\d+, reason=(.*?)\.$", re.M,
)
TELEMETRY = re.compile(r"Ping report: Workday telemetry (?:\*\*\*|\{)(.*?)(?:\*\*\*|\})$", re.M)
REGISTRY = "config/target_companies.yaml"
OVERLAY = "config/company_careers_reliability_repairs_v1.yaml"
CROSS_HOST = "Workday request deferred after cross-host throttling"
OVERFLOW = "Workday cooldown recovery deferred"
COOLDOWN = "source cooldown active"

# These named cohorts are disjoint additional completions in the scenarios.
EXPECTED = {
    "Twilio", "FANUC", "Solera Holdings", "ENMAX", "Hydro Ottawa",
}
OPTIMISTIC = EXPECTED | {
    "Amazon", "Deliveroo", "ExxonMobil", "Ubisoft", "Ovintiv",
    "AESO (Alberta Electric System Operator)", "ConocoPhillips", "Cenovus Energy",
}
ADAPTER_WORK = {
    "Twilio": ("Independent Greenhouse compact index after listed detail 404/410, or one transient GET retry",
               "Stable replacement and repeated 404 replay", "Confirm exact detail failure and full inventory"),
    "Amazon": ("One delayed eligible GET for the same search term and offset",
               "Reconciled multi-term scanner fixture", "Confirm status at failed page. Stale and held routes need separate evidence"),
    "FANUC": ("Stop ADP overlap early and preserve shared restart budget",
              "MyJobs overlap and full replacement fixture", "Confirm first and replacement traversal and exact total"),
}
STALE = {"xAI", "SpaceX", "Anysphere"}
ROOT_CAUSES = {
    "Twilio": "Accounting mismatch proved. A listing and detail failure for the same ID reproduces it offline. Production detail cause unobserved.",
    "Amazon": "Mid-traversal failure proved. Public reason omits HTTP status and the failing term or offset.",
    "FANUC": "Mutation proved. ADP can consume more of its shared budget after overlap. Production overlap details unobserved.",
    "xAI": "Repeated zero-job listing failure began on the same adapter and registry revision.",
    "SpaceX": "Repeated zero-job listing failure began on the same Greenhouse contract.",
    "Anysphere": "Repeated zero-job listing failure began on the same adapter and registry revision.",
    "Deliveroo": "Retained exact candidate needs a larger enumeration bound and adapter terminal evidence.",
    "Calix": "Missing reviewed Workday identity. Archived official route differs from configured site capitalization.",
    "ATCO": "A rejected listing application route prevents inventory accounting. Current exact rejection still needs a receipt.",
    "Atlassian": "Persistent identity failure. Public receipts omit the rejected posting URL or ID.",
    "Hexagon Autonomy & Positioning / NovAtel": "Current authoritative indexed terminal evidence missing.",
    "SECURE Energy Services": "Current authoritative indexed terminal evidence missing.",
}
WORKDAY_HOLD_CAUSES = {
    OVERFLOW: "Fixed staged queue deferred the source before transport. Current provider acceptance is unmeasured.",
    CROSS_HOST: "Shared transport pause after physical 429s across hosts. No POST dispatched for this source.",
    COOLDOWN: "Persisted exact-source cooldown was active.",
    "rate limited": "Physical 429 on the configured Workday route.",
}

BOARD_BATCH = {
    "Deliveroo": "Review existing 16-page candidate and exact 9-page rollback",
    "Atlassian": "Identify rejected stable job identity or apply route on its exact configured tenant",
    "Hexagon Autonomy & Positioning / NovAtel": "Review indexed next page and exact terminal range",
    "SECURE Energy Services": "Review indexed next page and exact terminal range",
    "ATCO": "Reconcile the rejected requisition and approved first-party application route",
}
IDENTITY_LEADS = {
    "Calix": "Prepared the exact first-party External candidate and lowercase-route rollback",
    "Valeo": "First-party exact board linkage. Prior mutation and roughly 50 POSTs before headroom",
    "Sierra Space": "First-party link names the sierraspace tenant. Replacement needs old-scope ownership review",
    "CIBC": "Campus versus search coverage and ownership crosswalk required",
    "OMERS": "First-party job links bind the board. Full default scope still needs first-party proof",
    "Helm Operations": "Prove equivalence between official Volaris portal and configured Workday location facet",
    "Dragonfly": "Prove exact regional scope mapping from the separate official recruiting routes",
    "Bose": "Resolve lack of overlap between official application paths and the configured CXS board",
    "PSP Investments": "Historical 404 on configured route. Verify authoritative replacement",
}


def load_revision_targets(sha):
    """Apply the current loader to the historical registry and repair inputs."""
    with tempfile.TemporaryDirectory() as directory:
        target_path, repair_path = (Path(directory) / Path(path).name for path in (REGISTRY, OVERLAY))
        for path, filename in ((REGISTRY, target_path), (OVERLAY, repair_path)):
            filename.write_bytes(subprocess.check_output(["git", "show", f"{sha}:{path}"], cwd=ROOT))
        with patch.multiple(
            registry, DEFAULT_REGISTRY_PATH=str(target_path), DEFAULT_RELIABILITY_REPAIRS_PATH=str(repair_path),
        ):
            targets = configure_student_targets(
                registry.load_target_companies(str(target_path), apply_reliability_repairs=True)
            )
    if len({target.name for target in targets}) != len(targets):
        raise ValueError(f"Company-name log join is ambiguous for {sha}")
    return targets


def read_log(path):
    raw = path.read_bytes()
    with ZipFile(path) as archive:
        log = archive.read("0_update-student-dashboard.txt").decode("utf-8")
    matches = COMPANY.findall(log)
    rows = {name: (status, int(jobs), reason) for name, status, jobs, reason in matches}
    if len(matches) != len(rows):
        raise ValueError(f"Duplicate source result in {path}")
    return rows, [json.loads("{" + data + "}") for data in TELEMETRY.findall(log)], sha256(raw).hexdigest()


def review_workday_telemetry(events, targets, rows):
    roster = {index: target for index, target in enumerate(targets, 1) if target.platform == "workday"}
    queues = [event for event in events if event["type"] == "workday_queue"]
    results = [event for event in events if event["type"] == "workday_result"]
    posts = sorted(
        (event for event in events if event["type"] == "workday_post"),
        key=lambda event: event["sequence"],
    )
    if (
        len(queues) != len(roster) or {event["source"]: event["name"] for event in queues}
        != {index: target.name for index, target in roster.items()}
        or len(results) != len(roster) or {event["source"] for event in results} != set(roster)
        or [event["sequence"] for event in posts] != list(range(1, len(posts) + 1))
        or not posts
    ):
        raise ValueError("Incomplete Workday receipt roster or physical sequence")
    by_source = defaultdict(list)
    rejects = []
    for post in posts:
        index = post["source"]
        target = roster[index]
        if post["host_id"] != WorkdayTelemetry.host_id(workday._expected_workday_host(target)):
            raise ValueError(f"Workday host binding mismatch for {target.name}")
        if post["status"] == 429:
            rejects.append({
                "company": target.name,
                "successful_posts_before_429": sum(row["status"] == 200 for row in by_source[index]),
                "retry_after": post["retry_after"],
                "cooldown_until": post["cooldown_until"],
            })
        by_source[index].append(post)

    complete = {}
    for event in results:
        index = event["source"]
        target = roster[index]
        receipts = by_source[index]
        if event["physical_posts"] != len(receipts):
            raise ValueError(f"Workday physical accounting mismatch for {target.name}")
        if (event["outcome"] == "complete") != (rows[target.name][0] == "complete"):
            raise ValueError(f"Workday terminal outcome mismatch for {target.name}")
        if event["outcome"] == "complete":
            if not receipts or any(row["status"] != 200 for row in receipts):
                raise ValueError(f"Complete result lacks clean physical receipts for {target.name}")
            complete[source_health_key(target)] = len(receipts)
    latencies = sorted(post["latency_seconds"] for post in posts)
    return {
        "physical_posts": len(posts),
        "workday_complete": len(complete),
        "p90_post_seconds": latencies[ceil(0.9 * len(latencies)) - 1],
        "rejects": rejects,
        "complete_post_counts": complete,
    }


def review_scheduled_workday_runs(index_path, archives, requested_runs):
    requested = set(requested_runs)
    if len(requested) != len(requested_runs):
        raise ValueError("Choose distinct scheduled run numbers")
    receipts = {}
    for line in index_path.read_text().splitlines():
        number, run_id, revision, trigger, conclusion, _ = line.split("\t")
        number = int(number)
        if number not in requested:
            continue
        if number in receipts or trigger != "schedule" or conclusion != "success":
            raise ValueError(f"Run #{number} must be one successful scheduled run")
        rows, events, archive_sha = read_log(archives / f"{number}.zip")
        targets = load_revision_targets(revision)
        if len(rows) != 533 or set(rows) != {target.name for target in targets}:
            raise ValueError(f"Run #{number} did not reconcile against 533 source results")
        receipts[number] = {
            "run": number, "run_id": int(run_id), "revision": revision, "trigger": trigger,
            "log_sha256": archive_sha, **review_workday_telemetry(events, targets, rows),
        }
    if requested != set(receipts):
        raise ValueError(f"Missing run provenance for {sorted(requested - set(receipts))}")
    return [receipts[number] for number in sorted(receipts)]


def write_csv(path, rows):
    with path.open("w", encoding="utf-8", newline="") as handle:
        writer = csv.DictWriter(handle, fieldnames=list(rows[0]), lineterminator="\n")
        writer.writeheader()
        writer.writerows(rows)


def describe(target, reason, history):
    if reason == "authoritative completion established":
        return "Maintain baseline", "Production COMPLETE in run #440", "Monitor scheduled regressions"
    if target.name in ADAPTER_WORK:
        return ADAPTER_WORK[target.name]
    if target.platform == "workday":
        if not _verified(target, workday._expected_workday_host(target)):
            if target.name == "Calix":
                return (
                    IDENTITY_LEADS[target.name], "Exact candidate scanner fixture with 11 jobs and one POST",
                    "Check both source keys and route scope. Require isolated PASS_COMPLETE within 4 physical requests",
                )
            action = IDENTITY_LEADS.get(target.name, "Obtain reviewed first-party employer, board and scope binding")
            return action, "Current config lacks valid authoritative Workday identity", "Identity and PASS_COMPLETE required"
        if history:
            return (
                "Adaptive rotation and return unused reservation to warm boards",
                "Historical exact-config COMPLETE and queue/cooldown fixtures",
                "New scheduled authoritative inventory required after provider eligibility",
            )
        return "Review exact board contract and provider outcome", "Zero same-key historical COMPLETE", "Fresh exact-board evidence required"
    if target.name in STALE:
        return (
            "Verify configured listing HTTP status and official routing",
            "Prior exact source completion and sustained unreachable outcomes",
            "One approved diagnostic GET per current endpoint. Review a replacement only with first-party scope proof",
        )
    if target.name in BOARD_BATCH:
        return BOARD_BATCH[target.name], "Existing board validation plan or retained diagnostics", "Bounded receipt and exact PASS_COMPLETE required"
    if reason == "collection changed during scan":
        return (
            "Require a stable independent traversal or reviewed authoritative snapshot",
            "Existing restart path. Per-page cause was omitted from production output",
            "Review both traversals' offsets, totals and overlap receipts",
        )
    return "Keep existing contract and establish source-specific evidence", "Public production outcome only", "No recovery credit"


def root_cause(target, reason):
    if reason == "authoritative completion established":
        return ""
    if target.name in ROOT_CAUSES:
        return ROOT_CAUSES[target.name]
    if target.platform == "workday":
        return WORKDAY_HOLD_CAUSES.get(reason, reason)
    if reason == "collection changed during scan":
        return "Collection contradiction observed. Specific offset, total or ID overlap unobserved."
    return reason


def reconcile(index_path, archives, output):
    by_revision = {}
    history = defaultdict(list)
    runs, telemetry = [], []
    for line in index_path.read_text().splitlines():
        number, run_id, revision, trigger, conclusion, created_at = line.split("\t")
        if 368 <= int(number) <= 440:
            runs.append((int(number), run_id, revision, trigger, conclusion, created_at))
    if {run[0] for run in runs} != set(range(368, 441)) or len(runs) != 73:
        raise ValueError("Expected distinct provenance for each run #368 through #440")

    timeline = []
    for number, run_id, revision, trigger, conclusion, created_at in sorted(runs):
        archive = archives / f"{number}.zip"
        rows, events, archive_sha = read_log(archive)
        entry = {
            "run": number, "run_id": run_id, "revision": revision, "trigger": trigger, "conclusion": conclusion,
            "created_at_utc": created_at, "log_sha256": archive_sha, "row_count": len(rows),
            "authoritative_complete": "", "workday_complete": "", "non_workday_complete": "",
            "workday_cooldown": "", "workday_overflow": "", "workday_cross_host": "",
            "workday_rate_limit_reason": "", "workday_physical_posts": "", "workday_physical_429": "",
        }
        timeline.append(entry)
        if conclusion != "success":
            continue
        if revision not in by_revision:
            by_revision[revision] = load_revision_targets(revision)
        targets = by_revision[revision]
        if set(rows) != {target.name for target in targets} or len(rows) != 533:
            raise ValueError(f"Run {number} does not reconcile against 533 historical sources")
        complete = sum(status == "complete" for status, _, _ in rows.values())
        workday_rows = [rows[target.name] for target in targets if target.platform == "workday"]
        workday_complete = sum(status == "complete" for status, _, _ in workday_rows)
        reasons = Counter(row[2] for row in workday_rows)
        entry.update(
            authoritative_complete=complete, workday_complete=workday_complete, non_workday_complete=complete - workday_complete,
            workday_cooldown=reasons[COOLDOWN], workday_overflow=reasons[OVERFLOW],
            workday_cross_host=reasons[CROSS_HOST], workday_rate_limit_reason=reasons["rate limited"],
        )
        for target in targets:
            name = target.name
            history[target.source_scope_key].append((number, source_health_key(target), *rows[name]))
        if events:
            review = review_workday_telemetry(events, targets, rows)
            entry.update(workday_physical_posts=review["physical_posts"], workday_physical_429=len(review["rejects"]))
            telemetry.append({"run": number, "run_id": int(run_id), "trigger": trigger, **review})
        if number == 440:
            baseline_targets, baseline = targets, rows
    if timeline[-1]["authoritative_complete"] != 363 or timeline[-1]["workday_complete"] != 11:
        raise ValueError("Run #440 baseline differs from 363 total and 11 Workday COMPLETE")

    ledger = []
    for target in baseline_targets:
        key = source_health_key(target)
        status, jobs, reason = baseline[target.name]
        observations = history[target.source_scope_key]
        same = [row for row in observations if row[1] == key]
        completions = [(n, count) for n, _, outcome, count, _ in same if outcome == "complete"]
        remediation, validation, verification = describe(target, reason, completions)
        latest, last_jobs = completions[-1] if completions else ("", None)
        candidate = status != "complete"
        ledger.append({
            "source_scope_key": target.source_scope_key, "company": target.name, "platform": target.platform,
            "source_health_key": key, "run440_status": status.upper(), "run440_jobs_fetched": jobs,
            "run440_observed_blocker": reason, "root_cause_or_evidence_limit": root_cause(target, reason),
            "config_authority": target.inventory_authority.value,
            "same_key_complete_runs": len(completions), "same_key_observed_runs": len(same),
            "scope_complete_runs": sum(outcome == "complete" for _, _, outcome, _, _ in observations),
            "scope_observed_runs": len(observations), "last_same_key_complete_run": latest,
            "last_same_key_complete_jobs": last_jobs,
            "workday_identity_valid": _verified(target, workday._expected_workday_host(target)) if target.platform == "workday" else "",
            "workday_post_floor": (
                max(1, ceil(last_jobs / workday.PAGE_SIZE))
                if target.platform == "workday" and last_jobs is not None else ""
            ),
            "remediation_or_dependency": remediation, "offline_evidence": validation,
            "expected_scenario_gain": int(candidate and target.name in EXPECTED),
            "optimistic_scenario_gain": int(candidate and target.name in OPTIMISTIC),
            "production_verification": verification,
        })

    baseline_complete = {row["source_scope_key"] for row in ledger if row["run440_status"] == "COMPLETE"}
    complete_by_run = defaultdict(set)
    for scope, observations in history.items():
        for number, _, outcome, _, _ in observations:
            if outcome == "complete":
                complete_by_run[number].add(scope)
    for entry in timeline:
        complete = complete_by_run[entry["run"]]
        successful = entry["conclusion"] == "success"
        entry.update(
            run440_completions_missing_in_run=len(baseline_complete - complete) if successful else "",
            completions_outside_run440_baseline=len(complete - baseline_complete) if successful else "",
        )

    expected = sum(row["expected_scenario_gain"] for row in ledger)
    optimistic = sum(row["optimistic_scenario_gain"] for row in ledger)
    if (expected, optimistic) != (len(EXPECTED), len(OPTIMISTIC)):
        raise ValueError("A projected gain overlaps with run #440 completion or is missing")
    output.mkdir(parents=True, exist_ok=True)
    write_csv(output / "source-ledger.csv", ledger)
    write_csv(output / "run-history.csv", timeline)
    (output / "workday-telemetry-review.json").write_text(json.dumps(telemetry, indent=2) + "\n")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("run_index", type=Path, help="TSV with run number, ID, revision, trigger, conclusion, and UTC creation")
    parser.add_argument("archives", type=Path, help="Directory with archived logs named by run number")
    parser.add_argument("output", type=Path)
    parser.add_argument("--scheduled-workday-run", type=int, action="append", default=[],
                        help="Review this scheduled run and write only its admission receipts to the output file")
    args = parser.parse_args()
    if args.scheduled_workday_run:
        receipts = review_scheduled_workday_runs(args.run_index, args.archives, args.scheduled_workday_run)
        args.output.write_text(json.dumps(receipts, indent=2) + "\n")
    else:
        reconcile(args.run_index, args.archives, args.output)


if __name__ == "__main__":
    main()
