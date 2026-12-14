"""Validate and reverse the exact production changes from the completed campaign."""
from dataclasses import asdict
from functools import lru_cache
from hashlib import sha256
import json
from pathlib import Path
import sys

import yaml

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))
REGISTRY = "config/target_companies.yaml"
PROOF = ROOT / "reports/recovery-2026-11-26/verified-activation.json"
PROOF_SHA256 = "e2731d8efe19a6286684dd909f7a667a59e115fd513e1386efe8464476ed68f2"
PORTFOLIO_ROLLBACK = ROOT / "reports/sustained-coverage-recovery/portfolio/activation-rollback.json"
PORTFOLIO_ROLLBACK_SHA256 = "cf8afb6225c8d77fd366777826cf3b5c1d915ca3ee8c10160a47a47b57817dc6"

# PR #32 parked Imperial Oil after the portfolio activation. The historical
# projection accepts only the two exact deployed YAML revisions.
MANUAL_REVIEW_FILE_SHA256 = {
    REGISTRY: "6698ae77ac8d931a492c94d9f3107c417d05ae8d598da65d56e67d81fd3d9820",
    "config/company_careers_reliability_repairs_v1.yaml":
        "c1f42a61db3f58f2a4ae4397f5fe5bbd584ee627810a53339676d0b774665dfb",
}
MANUAL_REVIEW_ROW_SHA256 = "abdf86c0c70ba5c483fb9e1f32cb8a3500d56f4427d2fb7b6bcd076a653a187c"
SOURCE_INTEGRITY = "src/scraper/company_careers/source_integrity.py"
SOURCE_INTEGRITY_BEFORE_SHA256 = "73c5076675a39ecda3e0271a54a32674d9ee78567dfed438c9bc7aa70c87ce36"
SOURCE_INTEGRITY_MANUAL_REVIEW_SHA256 = "535257c52f26db8fc061c2787369465dc22fbc843060e148d2481d3a102ff507"

CHARSET_REVISION = ROOT / "reports/active-coverage-phase1/charset-runtime-reversal.json"
CHARSET_REVISION_SHA256 = "d0d57596c443e7c0e24e8f2a46c5f4672e8b76d4ad30f363b41841deb5287ab1"

FRESHNESS_REVISION = ROOT / "reports/posting-freshness/runtime-reversal.json"
FRESHNESS_REVISION_SHA256 = "86717075ba800f91099696d78c8c73a76a9c41380f71e758795e30ff7ba841f3"
RETENTION_REVISION = ROOT / "reports/posting-freshness/retention-runtime-reversal.json"
RETENTION_REVISION_SHA256 = "862c72e9411b4d2a92c99688c7db20a2957055ed4bd985fe8e8b03086da02d76"


CANADA_REVISION = ROOT / "reports/canada-first-recovery/standalone/scotiabank-reversal.json"
CANADA_REVISION_SHA256 = "be151956303639737bf32eb465f39490833d69c7b0745dd6cce6f3386e20635a"
YYC_DISCOVERY = ROOT / "reports/recovery-methodology-2026-12-14/yyc-discovery-runtime-reversal.json"
YYC_DISCOVERY_SHA256 = "072627cfacdf65a83827567a016c7251b5223b513046e8d3f8dba381155a3cfe"


@lru_cache(maxsize=5)
def runtime_revision(record, expected_hash):
    raw = record.read_bytes()
    if digest(raw) != expected_hash:
        raise ValueError(f"Runtime reversal record changed: {record.name}")
    return json.loads(raw)["files"]


def digest(raw):
    return sha256(raw).hexdigest()


@lru_cache(maxsize=1)
def proof():
    raw = PROOF.read_bytes()
    if digest(raw) != PROOF_SHA256:
        raise ValueError("Completed campaign evidence changed")
    return json.loads(raw)


@lru_cache(maxsize=1)
def portfolio_rollback():
    raw = PORTFOLIO_ROLLBACK.read_bytes()
    if digest(raw) != PORTFOLIO_ROLLBACK_SHA256:
        raise ValueError("Coverage activation rollback record changed")
    return json.loads(raw)["files"]


def before_manual_review(path, raw):
    """Project the exact PR #32 quarantine edit into the historical input."""
    expected = MANUAL_REVIEW_FILE_SHA256.get(path)
    if expected is None or digest(raw) != expected:
        return raw
    raw = raw.replace(
        b"  - name: Imperial Oil\n    platform: manual_review\n",
        b"  - name: Imperial Oil\n    platform: static_html\n",
        1,
    )
    if digest(raw) != portfolio_rollback()[path]["after_sha256"]:
        raise ValueError(f"Imperial Oil quarantine reversal hash mismatch: {path}")
    return raw


def before_canada_revision(path, raw):
    """Project exact candidate bytes back to the recorded production revision."""
    for revision, expected_hash in (
        (YYC_DISCOVERY, YYC_DISCOVERY_SHA256),
        (CANADA_REVISION, CANADA_REVISION_SHA256),
    ):
        change = runtime_revision(revision, expected_hash).get(path)
        if change is None or digest(raw) != change["patched_sha256"]:
            continue
        lines = raw.decode().splitlines(keepends=True)
        for start, end, previous in reversed(change["reverse_edits"]):
            lines[start:end] = previous.splitlines(keepends=True)
        raw = "".join(lines).encode()
        if digest(raw) != change["original_sha256"]:
            raise ValueError("Canadian source rollback hash mismatch: " + path)
    return raw



def before_portfolio_activation(path, raw):
    """Reverse the four-source activation only from its exact reviewed files."""
    raw = before_manual_review(path, before_canada_revision(path, raw))
    record = portfolio_rollback().get(path)
    if record is None or digest(raw) != record["after_sha256"]:
        return raw
    for row in record["rows"].values():
        after = row["after"].encode()
        if raw.count(after) != 1:
            raise ValueError(f"Coverage activation cannot restore an exact row in {path}")
        raw = raw.replace(after, row["before"].encode(), 1)
    if digest(raw) != record["before_sha256"]:
        raise ValueError(f"Coverage activation rollback hash mismatch: {path}")
    return raw


def before_activation(path, raw):
    """Recover historical input bytes only from an exact recognized revision."""
    if path == SOURCE_INTEGRITY and digest(raw) == SOURCE_INTEGRITY_MANUAL_REVIEW_SHA256:
        start = raw.index(b'    if platform == "manual_review":\n')
        end = raw.index(b"    if contract is None:\n", start)
        raw = raw[:start] + raw[end:]
        if digest(raw) != SOURCE_INTEGRITY_BEFORE_SHA256:
            raise ValueError("Manual review contract reversal hash mismatch")
    raw = before_portfolio_activation(path, raw)
    for revision, expected_hash in (
        (CHARSET_REVISION, CHARSET_REVISION_SHA256),
        (RETENTION_REVISION, RETENTION_REVISION_SHA256),
        (FRESHNESS_REVISION, FRESHNESS_REVISION_SHA256),
    ):
        change = runtime_revision(revision, expected_hash).get(path)
        if not change or digest(raw) != change["patched_sha256"]:
            continue
        lines = raw.decode().splitlines(keepends=True)
        for start, end, previous in reversed(change["reverse_edits"]):
            lines[start:end] = previous.splitlines(keepends=True)
        raw = "".join(lines).encode()
        if digest(raw) != change["original_sha256"]:
            raise ValueError(f"Runtime reversal does not match {path}: {revision.name}")
    record = proof()
    loader = record["loader_rollback"]
    if path == loader["path"] and digest(raw) == loader["after_sha256"]:
        restored = raw.replace(loader["after"].encode(), loader["before"].encode(), 1)
        if digest(restored) != loader["before_sha256"]:
            raise ValueError("Certified activation loader rollback changed")
        return restored
    if path != REGISTRY or digest(raw) != record["registry_after_sha256"]:
        return raw
    for case in record["sources"].values():
        if case["registry_edit"]:
            after = case["after"].encode()
            if raw.count(after) != 1:
                raise ValueError("Certified activation cannot restore exact registry row")
            raw = raw.replace(after, case["before"].encode(), 1)
    if digest(raw) != record["registry_before_sha256"]:
        raise ValueError("Certified activation rollback hash mismatch")
    return raw


def predecessor_registry(payload):
    """Accept an exact prior or activated row and preserve unrelated rows."""
    for revision, expected_hash in (
        (YYC_DISCOVERY, YYC_DISCOVERY_SHA256),
        (CANADA_REVISION, CANADA_REVISION_SHA256),
    ):
        row = runtime_revision(revision, expected_hash)[REGISTRY]["row"]
        before, after = (yaml.safe_load(row[key])[0] for key in ("before", "after"))
        payload = {**payload, "target_companies": [
            before if entry == after else entry for entry in payload["target_companies"]
        ]}
    portfolio = {
        name: (yaml.safe_load(row["before"])[0], yaml.safe_load(row["after"])[0])
        for name, row in portfolio_rollback()[REGISTRY]["rows"].items()
    }
    current = {row["name"]: row for row in payload["target_companies"] if row["name"] in portfolio}
    if all(current.get(name) == after for name, (_, after) in portfolio.items()):
        payload = {**payload, "target_companies": [
            portfolio[row["name"]][0] if row["name"] in portfolio else row
            for row in payload["target_companies"]
        ]}
    changes = {
        name: (yaml.safe_load(case["before"])[0], yaml.safe_load(case["after"])[0])
        for name, case in proof()["sources"].items() if case["registry_edit"]
    }
    rows = []
    for row in payload["target_companies"]:
        if row["name"] == "Imperial Oil" and row.get("platform") == "manual_review":
            row_bytes = json.dumps(row, sort_keys=True, separators=(",", ":")).encode()
            if digest(row_bytes) == MANUAL_REVIEW_ROW_SHA256:
                row = {**row, "platform": "static_html"}
        if row["name"] in changes:
            before, after = changes[row["name"]]
            if row not in (before, after):
                raise ValueError("Unrelated source changed: " + row["name"])
            row = before
        rows.append(row)
    return {**payload, "target_companies": rows}


def validate():
    from src.scraper.company_careers.adapters.successfactors_table_recovery import is_reviewed
    from src.scraper.company_careers.registry import load_target_companies
    from src.scraper.company_careers.student_roles import configure_student_targets

    record = proof()
    raw = before_portfolio_activation(REGISTRY, (ROOT / REGISTRY).read_bytes())
    if digest(raw) != record["registry_after_sha256"]:
        raise ValueError("Certified registry bytes changed")
    before_activation(REGISTRY, raw)
    loader = record["loader_rollback"]
    loader_bytes = (ROOT / loader["path"]).read_bytes()
    if digest(loader_bytes) != loader["after_sha256"]:
        raise ValueError("Certified production loader changed")
    before_activation(loader["path"], loader_bytes)
    targets = {t.name: t for t in configure_student_targets(load_target_companies(apply_reliability_repairs=True))}
    if len(targets) != 533:
        raise ValueError("Production target count changed")
    for name, case in record["sources"].items():
        target = targets[name]
        materialized = json.dumps(asdict(target), sort_keys=True, separators=(",", ":")).encode()
        if (digest(materialized) != case["target_sha256"] or target.source_scope != case["source_scope"]
                or case["authority"] != "PASS_COMPLETE"):
            raise ValueError("Certified effective target changed: " + name)
        if case["platform"] == "sap_successfactors" and not is_reviewed(target):
            raise ValueError("Certified SAP parser is unreachable: " + name)
    return {name: case["jobs"] for name, case in record["sources"].items()}


if __name__ == "__main__":
    print(json.dumps(validate(), indent=2))
