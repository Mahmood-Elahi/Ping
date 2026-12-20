package ping

import (
	"fmt"
	"maps"
	"math"
	"strings"

	"golang.org/x/text/unicode/norm"
)

type observation struct {
	row      Object
	provider string
	scope    string
}
type observations struct {
	first   Object
	byScope map[string]observation
}

func normalizeScope(scope string) (string, error) {
	scope = norm.NFKC.String(first(scope, "default"))
	if !scopePattern.MatchString(scope) {
		return "", fmt.Errorf("invalid source scope %q", scope)
	}
	return scope, nil
}
func scopeKey(company, scope string) (string, error) {
	scope, err := normalizeScope(scope)
	if err != nil {
		return "", err
	}
	if canonical(company) == "" {
		return "", fmt.Errorf("missing scope company")
	}
	return (Target{Name: company, SourceScope: scope}).ScopeKey(), nil
}
func identityJob(m Object) (Job, error) {
	scope, err := normalizeScope(field(m, "source_scope"))
	if err != nil {
		return Job{}, err
	}
	j := Job{Company: field(m, "company"), Scope: scope, ID: field(m, "job_id"), Source: field(m, "source"),
		URL: field(m, "source_url", "apply_url", "url"), Title: field(m, "title"), Location: field(m, "location"), Raw: obj(m["raw_metadata"])}
	if eq := m["cross_source_equivalence"]; eq != nil {
		switch v := eq.(type) {
		case map[string]string:
			if v != nil {
				j.Equivalence = v
			}
		case Object:
			j.Equivalence = map[string]string{"kind": field(v, "kind"), "value": field(v, "value")}
		default:
			return Job{}, fmt.Errorf("invalid equivalence record")
		}
	}
	return j, nil
}
func descriptionIdentity(row Object) [4]string {
	var key [4]string
	for i, k := range []string{"company", "title", "location", "url"} {
		key[i] = strings.ToLower(field(row, k))
	}
	return key
}
func groupObservations(rows []Object) (map[string]observations, error) {
	incoming := make(map[string]observations, len(rows))
	for _, m := range rows {
		j, err := identityJob(m)
		if err != nil {
			return nil, err
		}
		key, err := j.Key()
		if err != nil {
			return nil, err
		}
		logical, err := scopeKey(j.Company, j.Scope)
		if err != nil {
			return nil, err
		}
		group, ok := incoming[key]
		if !ok {
			group = observations{m, map[string]observation{}}
			incoming[key] = group
		} else if !strings.HasPrefix(key, "equiv:") && descriptionIdentity(group.first) != descriptionIdentity(m) {
			return nil, fmt.Errorf("conflicting jobs share stable identity %q", key)
		}
		provider := j.ProviderKey()
		if other, ok := group.byScope[logical]; ok && other.provider != provider {
			return nil, fmt.Errorf("scope %q has conflicting provider keys for %q", logical, key)
		}
		group.byScope[logical] = observation{m, provider, j.Scope}
	}
	return incoming, nil
}

func ownership(entry Object, key string) Object {
	owners := Object{}
	for scope, v := range obj(entry["scope_ownership"]) {
		if m := obj(v); m != nil {
			owners[scope] = maps.Clone(m)
		}
	}
	if len(owners) == 0 {
		logical, _ := scopeKey(field(entry, "company"), field(entry, "source_scope"))
		owners[logical] = Object{"source_scope": entry["source_scope"], "provider_source_key": key, "last_seen_at": entry["last_seen_at"]}
	}
	// Schema version one clients can edit aggregate fields on a single owner.
	if len(owners) == 1 {
		for _, m := range owners {
			for _, k := range []string{"lifecycle_status", "missing_scan_count", "removed_at"} {
				obj(m)[k] = entry[k]
			}
		}
	}
	return owners
}

func updateOwnership(entry Object, key string, group observations, authority absenceEvidence, seenAt string, threshold int) {
	owners := ownership(entry, key)
	for logical, owner := range group.byScope {
		record := Object{"source_scope": owner.scope, "provider_source_key": owner.provider, "last_seen_at": seenAt,
			"lifecycle_status": active, "missing_scan_count": 0, "removed_at": nil}
		if explicitlyClosed(owner.row) {
			record["lifecycle_status"] = removed
			record["removed_at"] = first(field(owners[logical], "removed_at"), seenAt)
		}
		owners[logical] = record
	}
	for logical, raw := range owners {
		owner := obj(raw)
		_, present := group.byScope[logical]
		if present || !authority.complete[logical] || authority.protected[field(owner, "provider_source_key")] || owner["lifecycle_status"] == removed {
			continue
		}
		count := max(0, number(owner["missing_scan_count"])) + 1
		owner["missing_scan_count"] = count
		owner["lifecycle_status"] = missing
		if count >= threshold {
			owner["lifecycle_status"] = removed
			owner["removed_at"] = first(field(owner, "removed_at"), seenAt)
		}
	}
	entry["scope_ownership"] = owners
	aggregate(entry, owners, seenAt)
}

// An active owner always wins. Otherwise take the least advanced missing
// count among owners in the winning state.
func aggregate(entry Object, owners Object, seenAt string) {
	pending, closed := math.MaxInt, math.MaxInt
	for _, raw := range owners {
		m := obj(raw)
		count := max(0, number(m["missing_scan_count"]))
		switch m["lifecycle_status"] {
		case removed:
			closed = min(closed, count)
		case missing:
			pending = min(pending, count)
		default:
			entry["lifecycle_status"], entry["missing_scan_count"], entry["removed_at"] = active, 0, nil
			return
		}
	}
	if pending != math.MaxInt {
		entry["lifecycle_status"], entry["missing_scan_count"], entry["removed_at"] = missing, pending, nil
	} else {
		entry["lifecycle_status"], entry["missing_scan_count"], entry["removed_at"] = removed, closed, first(field(entry, "removed_at"), seenAt)
	}
}
