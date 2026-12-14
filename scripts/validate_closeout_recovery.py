"""Check historical live campaign evidence and exact activation rollback."""
from dataclasses import asdict
from functools import lru_cache
from hashlib import sha256
import json
from pathlib import Path
import sys

import yaml

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))
from scripts import validate_certified_recovery_activation as activation

PACKAGE = ROOT / "reports/recovery-closeout-activation-2026-11-24/certificates.json"
SEAL = "c00334b890658dceb71e964ad6ee47541089274f6a416366c874223def577842"
REGISTRY = "config/target_companies.yaml"
OVERLAY = "config/company_careers_reliability_repairs_v1.yaml"
RUN466_SYNC = ROOT / "reports/run-466-implementation/sync-runtime-reversal.json"
RUN466_SYNC_SHA256 = "49cc241cc6c100c2f3fcd724e0a81c5cd72eff8639c5eebdd9f6cb4fe6f5a02c"
RUN466_TELEMETRY = ROOT / "reports/run-466-implementation/telemetry-runtime-reversal.json"
RUN466_TELEMETRY_SHA256 = "2a1cb5bf31933d52e53d55fd5cafb5650aa0922c3fa8dc75519a4151cfc447c9"
DAYFORCE_IDENTITY_REVISION = ROOT / "reports/accelerated-coverage-recovery-2026-12-13/non-workday/dayforce-identity-reversal.json"
DAYFORCE_IDENTITY_REVISION_SHA256 = "a0b12abe5393fe3b2aa3101fed7a6d0bad0306ec3f5cb1d028077775906d50fa"
WORKDAY_COST_REVISION = ROOT / "reports/workday-partition-cost/runtime-reversal.json"
WORKDAY_COST_REVISION_SHA256 = "3ccf18cc21bb3bf50d7159405e6aa04bfdaa282faa37085eab48c37d33890bca"
WORKDAY_INPUT_REVISION = ROOT / "reports/workday-input-validation/runtime-reversal.json"
WORKDAY_INPUT_REVISION_SHA256 = "167531f98b69501fea32bcff283c61bbddd0329a98303e9cbb2f09756140df9a"
ADP_LOCATIONS_REVISION = ROOT / "reports/adp-location-order/runtime-reversal.json"
ADP_LOCATIONS_REVISION_SHA256 = "1ac5a0b9b8ffbd0d3f6a8336e0ddd7546214631bc4c0b524f11ca2a48446a22d"
EIGHTFOLD_REVISION = ROOT / "reports/eightfold-terminal/runtime-reversal.json"
EIGHTFOLD_REVISION_SHA256 = "5fd33610db41d4df0f1a0a0dec6a9654c51ce8f177cd4fd27b6ca53798e77b4f"
D1_REVISION = ROOT / "reports/workday-post-pause-trial/runtime-reversal.json"
D1_REVISION_SHA256 = "3f7c9550cd1d4ae729ee811702e1a89851352e275fb5dbd53aea06973e26536e"
B1A_REVISION = ROOT / "reports/workday-recovery-identity-gate/runtime-reversal.json"
B1A_REVISION_SHA256 = "55007f16f14052d2b17fc572f768e948e8fa65f81f4a624b9a4ee0a08164cd63"
A2_REVISION = ROOT / "reports/a2-acquisition-reporting/runtime-reversal.json"
A2_REVISION_SHA256 = "1a10e727559e41aa3bb2e5405b077ff89d20881856bcfe911b30cba7120d98f1"
SUSTAINED_COVERAGE_REVISION = ROOT / "reports/sustained-coverage-recovery/adapter-runtime-reversal.json"
SUSTAINED_COVERAGE_REVISION_SHA256 = "903ee90b8902cc4106c3c24d11706e63c24d9d6edbba1f02282dfdf472302899"
SHOPIFY_ROLE_BROWSER_REVISION = ROOT / "reports/canada-first-recovery/standalone/shopify-role-browser-reversal.json"
SHOPIFY_ROLE_BROWSER_REVISION_SHA256 = "9ef2593d0b5e9fe3687e567f9ea5a30725f1eec6ed72147c10ee4cf574d4cb8e"
RECOVERY_PORTFOLIO_REVISION = ROOT / "reports/sustained-coverage-recovery/portfolio/runtime-reversal.json"
RECOVERY_PORTFOLIO_SHA256 = "acc5217f1ffb391bec9696d1d8ba162e435c9870f5567bffcd9027527ff54072"
WORKDAY_PILOT_REVISION = ROOT / "reports/sustained-coverage-recovery/workday-runtime-reversal.json"
WORKDAY_PILOT_REVISION_SHA256 = "cf71fc87b4b0ec00adfa113fa16d62c3f30f68c7b55d58cdc24d48bbbd7e6613"
ADAPTIVE_REVISION = ROOT / "reports/workday-adaptive-admission/runtime-reversal.json"
ADAPTIVE_REVISION_SHA256 = "bf57a3283f7af960aa9bc630dd6127359e04a199a6e519ba40559e6e23ca621c"
TELEMETRY_REVISION = ROOT / "reports/workday-telemetry/runtime-reversal.json"
TELEMETRY_REVISION_SHA256 = "5531bcbfca111fc43d21ea8cb85e460af1737a4b64eaf7209b9dc947b479c3f3"
BATCH_REVISION = ROOT / "reports/recovery-2026-11-27/runtime-reversal.json"
BATCH_REVISION_SHA256 = "eef709aa456bb1c6da9d598c5c108843f914d2b15b477c036b3c8a3f1877cb91"
COLLECTION_REVISION = ROOT / "reports/recovery-2026-11-26/collection-runtime-reversal.json"
COLLECTION_REVISION_SHA256 = "0f8ccb53065dd713390eb6a7d05bf09af5906fdca60540459f5bc04dfb2c19b4"
WORKDAY_COOLDOWN_REVISION = ROOT / "reports/recovery-2026-11-26/workday-cooldown-runtime-reversal.json"
WORKDAY_COOLDOWN_REVISION_SHA256 = "eee44ced54307498019585ac4d8e983934b23aec914899eb8ddcfb3a52e349c4"
RECOVERY_REVISION = ROOT / "reports/recovery-2026-11-25/historical-reversal.json"
RECOVERY_REVISION_SHA256 = "8e5954951b8dd0100e3fb170f0c094798aa095faf479465ef71c1c02728b96bc"
FAILURE_DIAGNOSTICS_REVISION = ROOT / "reports/source-failure-diagnostics/runtime-reversal.json"
FAILURE_DIAGNOSTICS_REVISION_SHA256 = "c9797675a56a5decee74ba148958bdb8f2187ac4d8777ca713556af95e048231"


def digest(raw):
    return sha256(raw).hexdigest()


def certificate():
    raw = PACKAGE.read_bytes()
    if digest(raw) != SEAL:
        raise ValueError("Closeout certificate changed")
    return json.loads(raw)


@lru_cache(maxsize=17)
def recovery_revision(path=RECOVERY_REVISION, expected_sha256=RECOVERY_REVISION_SHA256):
    evidence = path.read_bytes()
    if digest(evidence) != expected_sha256:
        raise ValueError("Offline recovery reversal record changed")
    return json.loads(evidence)["files"]


def before_run466_revisions(path, raw):
    """Restore only the exact reviewed run #466 release bytes for historical checks."""
    for revision in (
        recovery_revision(RUN466_TELEMETRY, RUN466_TELEMETRY_SHA256),
        recovery_revision(RUN466_SYNC, RUN466_SYNC_SHA256),
    ):
        raw = _restore_exact_runtime_revision(path, raw, revision)
    return raw


def before_recovery_revision(path, raw):
    """Reconstruct certificate-era bytes from the exact offline recovery patch."""
    identity_patch = recovery_revision(DAYFORCE_IDENTITY_REVISION, DAYFORCE_IDENTITY_REVISION_SHA256)
    raw = restore_runtime_revision(path, raw, identity_patch)
    cost_planner = recovery_revision(WORKDAY_COST_REVISION, WORKDAY_COST_REVISION_SHA256)
    raw = restore_runtime_revision(path, raw, cost_planner)
    workday_input = recovery_revision(WORKDAY_INPUT_REVISION, WORKDAY_INPUT_REVISION_SHA256)
    raw = restore_runtime_revision(path, raw, workday_input)
    adp = recovery_revision(ADP_LOCATIONS_REVISION, ADP_LOCATIONS_REVISION_SHA256)
    raw = restore_runtime_revision(path, raw, adp)
    diagnostics = recovery_revision(FAILURE_DIAGNOSTICS_REVISION, FAILURE_DIAGNOSTICS_REVISION_SHA256)
    raw = restore_runtime_revision(path, raw, diagnostics)
    shopify = recovery_revision(SHOPIFY_ROLE_BROWSER_REVISION, SHOPIFY_ROLE_BROWSER_REVISION_SHA256)
    raw = restore_runtime_revision(path, raw, shopify)
    eightfold = recovery_revision(EIGHTFOLD_REVISION, EIGHTFOLD_REVISION_SHA256)
    raw = restore_runtime_revision(path, raw, eightfold)
    d1 = recovery_revision(D1_REVISION, D1_REVISION_SHA256)
    record = d1.get(path)
    if record is not None and digest(raw) not in (record["patched_sha256"], record["original_sha256"]):
        raise ValueError("Unexpected Workday resumption runtime: " + path)
    raw = restore_runtime_revision(path, raw, d1)
    b1a = recovery_revision(B1A_REVISION, B1A_REVISION_SHA256)
    raw = restore_runtime_revision(path, raw, b1a)
    a2 = recovery_revision(A2_REVISION, A2_REVISION_SHA256)
    raw = restore_runtime_revision(path, raw, a2)
    portfolio = recovery_revision(RECOVERY_PORTFOLIO_REVISION, RECOVERY_PORTFOLIO_SHA256)
    raw = restore_runtime_revision(path, raw, portfolio)
    pilot = recovery_revision(WORKDAY_PILOT_REVISION, WORKDAY_PILOT_REVISION_SHA256)
    raw = activation.before_activation(path, restore_runtime_revision(path, raw, pilot))
    revisions = (
        recovery_revision(SUSTAINED_COVERAGE_REVISION, SUSTAINED_COVERAGE_REVISION_SHA256),
        recovery_revision(ADAPTIVE_REVISION, ADAPTIVE_REVISION_SHA256),
        recovery_revision(TELEMETRY_REVISION, TELEMETRY_REVISION_SHA256),
        recovery_revision(BATCH_REVISION, BATCH_REVISION_SHA256),
        recovery_revision(COLLECTION_REVISION, COLLECTION_REVISION_SHA256),
        recovery_revision(WORKDAY_COOLDOWN_REVISION, WORKDAY_COOLDOWN_REVISION_SHA256),
        recovery_revision(),
    )
    for revision in revisions:
        raw = restore_runtime_revision(path, raw, revision)
    if path == "src/scraper/company_careers/adapters/adp.py":
        # The historical freshness edit predates sustained ADP changes.
        freshness = activation.runtime_revision(activation.FRESHNESS_REVISION, activation.FRESHNESS_REVISION_SHA256)
        raw = restore_runtime_revision(path, raw, freshness)
    return raw


def restore_runtime_revision(path, raw, revision):
    raw = before_run466_revisions(path, raw)
    return _restore_exact_runtime_revision(path, raw, revision)


def _restore_exact_runtime_revision(path, raw, revision):
    change = revision.get(path)
    if change is None or digest(raw) != change["patched_sha256"]:
        return raw
    lines = raw.decode().splitlines(keepends=True)
    for start, end, previous in reversed(change["reverse_edits"]):
        lines[start:end] = previous.splitlines(keepends=True)
    restored = "".join(lines).encode()
    if digest(restored) != change["original_sha256"]:
        raise ValueError("Offline recovery reversal failed: " + path)
    return restored


def validate_eightfold_revision(root):
    """Verify the current receipt runtime before composing historical reversals."""
    revision = recovery_revision(EIGHTFOLD_REVISION, EIGHTFOLD_REVISION_SHA256)
    cost_planner = recovery_revision(WORKDAY_COST_REVISION, WORKDAY_COST_REVISION_SHA256)
    diagnostics = recovery_revision(FAILURE_DIAGNOSTICS_REVISION, FAILURE_DIAGNOSTICS_REVISION_SHA256)
    for path, change in revision.items():
        raw = (root / path).read_bytes()
        raw = restore_runtime_revision(path, raw, cost_planner)
        raw = restore_runtime_revision(path, raw, diagnostics)
        if digest(raw) != change["patched_sha256"]:
            raise ValueError("Unexpected Eightfold terminal runtime: " + path)
        restore_runtime_revision(path, raw, revision)


def predecessor_bytes(path, raw):
    raw = before_recovery_revision(path, raw)
    proof = certificate()
    record = proof["files"].get(path)
    if record is None or digest(raw) == record["previous"]:
        return raw
    if digest(raw) != record["current"] or record["previous"] is None:
        raise ValueError("Unexpected closeout file: " + path)
    if path in (REGISTRY, OVERLAY):
        for source in proof["sources"]:
            row = source.get("rows", {}).get(path)
            if row:
                after = row["after"].encode()
                if raw.count(after) != 1:
                    raise ValueError("Cannot restore exact row: " + source["company"])
                raw = raw.replace(after, row["before"].encode(), 1)
    else:
        lines = raw.decode().splitlines(True)
        for start, end, previous in reversed(record["reverse_edits"]):
            lines[start:end] = previous.splitlines(True)
        raw = "".join(lines).encode()
    if digest(raw) != record["previous"]:
        raise ValueError("Closeout rollback mismatch: " + path)
    return raw


def prior_registry(payload):
    payload = activation.predecessor_registry(payload)
    rows = {s["company"]: s["rows"][REGISTRY] for s in certificate()["sources"] if "rows" in s}
    current = {r["name"]: r for r in payload["target_companies"] if r["name"] in rows}
    for stage in ("after", "before"):
        if all(current.get(name) == yaml.safe_load(row[stage])[0] for name, row in rows.items()):
            return {**payload, "target_companies": [
                yaml.safe_load(rows[r["name"]]["before"])[0] if r["name"] in rows else r
                for r in payload["target_companies"]
            ]}
    raise ValueError("Unexpected change in a closeout registry row")


def validate():
    """Validate the original certificates and current certified target bindings."""
    from src.scraper.company_careers.adapters import static_html, successfactors_table_recovery
    from src.scraper.company_careers.registry import load_target_companies
    from src.scraper.company_careers.student_roles import configure_student_targets

    validate_eightfold_revision(ROOT)
    proof = certificate()
    for path, record in proof["files"].items():
        raw = (ROOT / path).read_bytes()
        raw = before_recovery_revision(path, raw)
        if digest(raw) != record["current"]:
            raise ValueError("Activated file differs from reviewed version: " + path)
        if record["previous"]:
            predecessor_bytes(path, raw)
    for path, expected in proof["production_runtime_sha256"].items():
        raw = before_recovery_revision(path, (ROOT / path).read_bytes())
        if digest(raw) != expected:
            raise ValueError("Reviewed production runtime changed: " + path)
    targets = {t.name: t for t in configure_student_targets(load_target_companies(apply_reliability_repairs=True))}
    if len(targets) != 533:
        raise ValueError("Production registry membership changed")
    for source in proof["sources"]:
        target = targets[source["company"]]
        data = json.dumps(asdict(target), sort_keys=True, separators=(",", ":")).encode()
        if digest(data) != source["target_sha256"] or target.source_scope_key != source["scope"]:
            raise ValueError("Certified target or scope changed: " + target.name)
        if source["campaign"] == 3:
            if target.platform == "static_html":
                static_html.validate_target(target)
            elif not successfactors_table_recovery.is_reviewed(target):
                raise ValueError("Certified table parser is unreachable: " + target.name)
    return {s["company"]: s["jobs"] for s in proof["sources"]}


if __name__ == "__main__":
    print(json.dumps(validate(), indent=2))
