"""Deterministic, configuration-only reporting for Phase 5 coverage work."""

from __future__ import annotations

from collections import defaultdict
from pathlib import Path
from typing import Any, Mapping

import yaml

from src.utils.source_scope import (
    normalize_canonical_company,
    normalize_source_scope,
)


def build_registry_scope_metrics(path: str | Path) -> dict[str, Any]:
    """Count canonical companies and logical scopes in any target registry."""
    entries = _yaml(path).get("target_companies")
    if not isinstance(entries, list) or not all(
        isinstance(entry, Mapping) for entry in entries
    ):
        raise ValueError("Registry must contain target_companies")
    scopes: dict[str, set[str]] = defaultdict(set)
    for entry in entries:
        company = normalize_canonical_company(entry.get("name"))
        if not company:
            raise ValueError("Registry company name cannot be empty")
        scope = normalize_source_scope(entry.get("source_scope"))
        if scope in scopes[company]:
            raise ValueError(
                f"Duplicate configured source scope: {entry.get('name')} / {scope}"
            )
        scopes[company].add(scope)
    multi_scope = sorted(company for company, values in scopes.items() if len(values) > 1)
    return {
        "canonical_companies": len(scopes),
        "configured_sources": len(entries),
        "source_scopes": sum(len(values) for values in scopes.values()),
        "companies_with_multiple_recruiting_scopes": len(multi_scope),
        "multi_scope_companies": multi_scope,
    }


def _yaml(path: str | Path) -> dict[str, Any]:
    value = yaml.safe_load(Path(path).read_text(encoding="utf-8")) or {}
    if not isinstance(value, Mapping):
        raise ValueError(f"Expected a YAML mapping: {path}")
    return dict(value)


def load_phase5_candidates(
    path: str | Path,
) -> list[dict[str, Any]]:
    entries = _yaml(path).get("phase5_candidates")
    if not isinstance(entries, list) or not all(
        isinstance(entry, Mapping) for entry in entries
    ):
        raise ValueError("Phase 5 candidate registry must contain phase5_candidates")
    normalized: list[dict[str, Any]] = []
    for raw in entries:
        entry = dict(raw)
        canonical_company = str(
            entry.get("canonical_company") or entry.get("company") or ""
        ).strip()
        source_scope = normalize_source_scope(
            entry.get("source_scope") or entry.get("scope")
        )
        if not canonical_company:
            raise ValueError("Phase 5 candidate canonical_company cannot be empty")
        if entry.get("status") == "READY_FOR_CANARY" and (
            "canonical_company" not in entry or "source_scope" not in entry
        ):
            raise ValueError(
                "READY_FOR_CANARY candidates require explicit canonical_company and source_scope"
            )
        entry["canonical_company"] = canonical_company
        entry["source_scope"] = source_scope
        normalized.append(entry)
    return normalized
