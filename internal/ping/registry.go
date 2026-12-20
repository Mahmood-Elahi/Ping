package ping

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"unicode/utf16"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
	"gopkg.in/yaml.v3"
)

type Object = map[string]any

func clean(v string) string     { return strings.Join(strings.Fields(v), " ") }
func fold(s string) string      { return cases.Fold().String(clean(s)) }
func canonical(s string) string { return fold(norm.NFKC.String(s)) }
func first(ss ...string) string {
	for _, v := range ss {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
func contains(s string, options ...string) bool { return slices.Contains(options, s) }
func digest(s string) string                    { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

// Persisted hashes use compact, sorted JSON with literal angle brackets and ampersands.
func compact(v any) string {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		panic(err)
	}
	return strings.TrimSuffix(b.String(), "\n")
}
func asciiJSON(v any) string {
	var b strings.Builder
	for _, r := range compact(v) {
		if r < 127 {
			b.WriteRune(r)
		} else {
			for _, u := range utf16.Encode([]rune{r}) {
				fmt.Fprintf(&b, `\u%04x`, u)
			}
		}
	}
	return b.String()
}

var scopePattern = regexp.MustCompile(`^[a-z0-9]+(?:[a-z0-9_]*[a-z0-9])?(?::[a-z0-9]+(?:[a-z0-9_]*[a-z0-9])?)?$`)

func (t Target) ScopeKey() string { return canonical(t.Name) + "::" + first(t.SourceScope, "default") }
func (t Target) Family() string   { return strings.TrimPrefix(t.Platform, "custom:") }

func readYAML(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return yaml.Unmarshal(b, v)
}
func HTTPS(s string) bool {
	u, e := url.Parse(s)
	return e == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && (u.Port() == "" || u.Port() == "443")
}
func host(s string) string {
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}
func (t Target) values() Object {
	var fields Object
	b, _ := json.Marshal(t)
	if err := json.Unmarshal(b, &fields); err != nil {
		panic(err)
	}
	for k, v := range fields {
		if v == "" {
			fields[k] = nil
		}
	}
	return fields
}

func (t Target) Check() error {
	if t.Name == "" || !scopePattern.MatchString(t.SourceScope) {
		return fmt.Errorf("invalid scope %s", t.ScopeKey())
	}
	if !contains(t.InventoryAuthority, "authoritative", "discovery_only") {
		return fmt.Errorf("invalid inventory authority")
	}
	if t.MaxJobs < 1 || t.MaxPages < 1 || t.PageSize < 1 || t.MaxResponseBytes < 1 || t.ProtocolRequestBudget < 1 {
		return fmt.Errorf("invalid safety bounds")
	}
	c, ok := contracts[t.Family()]
	if !ok {
		return fmt.Errorf("platform %q has no reviewed contract", t.Platform)
	}
	fields := t.values()
	for _, group := range c.Required {
		found := false
		for _, field := range strings.Fields(group) {
			switch v := fields[field].(type) {
			case string:
				found = found || strings.TrimSpace(v) != ""
			case []any:
				found = found || len(v) > 0
			case bool:
				found = found || v
			}
		}
		if !found {
			return fmt.Errorf("missing identity (%s)", group)
		}
	}
	if c.URLs != "" {
		ok = false
		for _, k := range strings.Fields(c.URLs) {
			if s, _ := fields[k].(string); HTTPS(s) {
				ok = true
			}
		}
		if !ok {
			return fmt.Errorf("missing HTTPS source (%s)", c.URLs)
		}
	}
	if c.ApplyHosts && len(t.AllowedApplyHosts) == 0 {
		return fmt.Errorf("missing apply hosts")
	}
	for _, list := range [][]string{t.AllowedApplyHosts, t.AllowedSourceHosts} {
		for _, h := range list {
			if h == "" || strings.ContainsAny(h, " /:@?#\\\n\t") {
				return fmt.Errorf("invalid host")
			}
		}
	}
	return nil
}

func (t *Target) defaults(production bool) {
	t.Name = strings.TrimSpace(t.Name)
	t.Platform = strings.TrimSpace(t.Platform)
	t.SourceScope = first(norm.NFKC.String(t.SourceScope), "default")
	t.InventoryAuthority = first(t.InventoryAuthority, "authoritative")
	if t.SiteIDs == nil {
		t.SiteIDs = []string{}
	}
	if t.AppliedFacets == nil {
		t.AppliedFacets = map[string][]string{}
	}
	if t.WorkdayIdentity == nil {
		t.WorkdayIdentity = map[string]string{}
	}
	if t.DayforceIdentity == nil {
		t.DayforceIdentity = map[string]string{}
	}
	for _, m := range []map[string]string{t.DayforceIdentity, t.WorkdayIdentity} {
		for k, v := range m {
			m[k] = strings.TrimSpace(v)
			if m[k] == "" {
				delete(m, k)
			}
		}
	}
	for _, p := range []*[]string{&t.AllowedApplyHosts, &t.AllowedSourceHosts, &t.DepartmentAllowlist, &t.SearchTerms, &t.LocationFields} {
		if *p == nil {
			*p = []string{}
		}
	}
	if production && !t.PreserveBounds {
		bounds := map[string][2]int{"ashby": {1, 10000}, "greenhouse": {1, 10000}, "lever": {25, 500}, "phenom": {50, 500}, "sap_successfactors": {20, 500}, "workday": {25, 500}}
		if b, ok := bounds[t.Platform]; ok {
			if t.MaxPages >= 0 && t.MaxPages <= 2 {
				t.MaxPages = b[0]
			}
			if t.MaxJobs == 0 || t.MaxJobs == 20 {
				t.MaxJobs = b[1]
			}
		}
	}
	for p, n := range map[*int]int{&t.MaxPages: 5, &t.MaxJobs: 20, &t.PageSize: 10, &t.WorkdayRequestBudget: 500, &t.WorkdayMaxPartitionDepth: 3, &t.WorkdayMaxPartitions: 128, &t.WorkdayMaxJobs: 10000, &t.ProtocolRequestBudget: 2500, &t.MaxScripts: 20, &t.MaxResponseBytes: 3000000, &t.MaxScriptBytes: 1000000} {
		if *p == 0 {
			*p = n
		}
	}
	t.SourceActivation = "active"
	if _, ok := contracts[t.Family()]; !ok {
		t.SourceActivation = "quarantined"
	} else if t.Check() != nil {
		t.SourceActivation = "partial"
	}
}
func (t *Target) student() {
	switch t.Family() {
	case "amazon", "google", "meta":
		t.SearchTerms = slices.Clone(studentQueries)
	case "greenhouse":
		t.SelectiveDetailEnrichment = true
	case "sap_successfactors":
		if t.EndpointVariant == "rmk_columnized" {
			t.SelectiveDetailEnrichment = true
		}
	}
}

// Registry loads only the production source file. Repairs replace a row in full.
func Registry(dir string, repairs, student bool) ([]Target, error) {
	var src struct {
		Targets []Target `yaml:"target_companies"`
	}
	if err := readYAML(dir+"/target_companies.yaml", &src); err != nil {
		return nil, err
	}
	if len(src.Targets) == 0 {
		return nil, fmt.Errorf("no production targets")
	}
	overlay := map[string]Target{}
	if repairs {
		var changes struct {
			Rows []Target `yaml:"company_careers_reliability_repairs"`
		}
		if err := readYAML(dir+"/company_careers_reliability_repairs_v1.yaml", &changes); err != nil {
			return nil, err
		}
		for _, t := range changes.Rows {
			k := canonical(t.Name)
			if _, dup := overlay[k]; dup || k == "" {
				return nil, fmt.Errorf("invalid repair for %s", k)
			}
			overlay[k] = t
		}
	}
	scopes := map[string]bool{}
	for i := range src.Targets {
		t := &src.Targets[i]
		k := canonical(t.Name)
		if change, ok := overlay[k]; ok {
			*t = change
			delete(overlay, k)
		}
		t.defaults(true)
		if student {
			t.student()
		}
		if t.Platform != "manual_review" {
			if err := t.Check(); err != nil {
				return nil, fmt.Errorf("%s: %w", t.Name, err)
			}
		}
		if scopes[t.ScopeKey()] || !scopePattern.MatchString(t.SourceScope) || k == "" {
			return nil, fmt.Errorf("duplicate or invalid scope %s", t.ScopeKey())
		}
		scopes[t.ScopeKey()] = true
	}
	if len(overlay) > 0 {
		return nil, fmt.Errorf("orphaned reliability repair")
	}
	return src.Targets, nil
}

func stableConfig(v any) any {
	switch a := v.(type) {
	case Object:
		out := Object{}
		for k, w := range a {
			out[fold(k)] = stableConfig(w)
		}
		return out
	case []any:
		for i, w := range a {
			a[i] = stableConfig(w)
		}
		slices.SortFunc(a, func(a, b any) int { return strings.Compare(asciiJSON(a), asciiJSON(b)) })
		return a
	case nil:
		return nil
	default:
		return fold(fmt.Sprint(a))
	}
}

var healthFields = strings.Fields(`slug tenant wd_subdomain site_id site_ids site_number organization_id board_id client_guid index_name ref_num locale careers_url search_url endpoint_variant endpoint_url listing_url pagination_url_template applied_facets workday_identity dayforce_identity identity_regex allowed_source_hosts allowed_apply_hosts browser_static_variant browser_identity_selector browser_identity_regex single_page_collection pagination_contract next_page_selector`)

func (t Target) HealthKey() string {
	name, p := fold(t.Name), fold(t.Platform)
	fields := t.values()
	key := Object{"company": name, "platform": p}
	for _, k := range healthFields {
		v := fields[k]
		if v == nil || v == "" {
			continue
		}
		if a, ok := v.([]any); ok && len(a) == 0 {
			continue
		}
		if a, ok := v.(Object); ok && len(a) == 0 {
			continue
		}
		key[k] = stableConfig(v)
	}
	prefix := p + ":" + name + ":"
	if t.SourceScope != "" && t.SourceScope != "default" {
		key["source_scope"] = t.SourceScope
		prefix += t.SourceScope + ":"
	}
	return prefix + digest(asciiJSON(key))[:16]
}
