package ping

import (
	"fmt"
	"golang.org/x/text/unicode/norm"
	"html"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

type Job struct {
	priority    int               // temporary group for bounded hydration
	ID          string            `json:"job_id"`
	Title       string            `json:"title"`
	Company     string            `json:"company"`
	Location    string            `json:"location"`
	URL         string            `json:"url"`
	Updated     string            `json:"updated_at"`
	Source      string            `json:"source"`
	Departments []string          `json:"departments"`
	Offices     []string          `json:"offices"`
	Description string            `json:"description"`
	Raw         Object            `json:"raw_metadata"`
	Scope       string            `json:"source_scope"`
	Equivalence map[string]string `json:"cross_source_equivalence"`
	Brands      []string          `json:"child_brands"`
}

func (t Target) job(source, id, title, location, link string) Job {
	return Job{ID: strings.TrimSpace(id), Title: strings.TrimSpace(title), Company: t.Name, Location: strings.TrimSpace(location), URL: strings.TrimSpace(link), Source: source, Scope: first(t.SourceScope, "default"), Raw: Object{}, Departments: []string{}, Offices: []string{}, Brands: []string{}}
}
func unique(ss ...string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, s := range ss {
		s = clean(s)
		k := fold(s)
		if k != "" && !seen[k] {
			seen[k] = true
			out = append(out, s)
		}
	}
	return out
}

var breaks = regexp.MustCompile(`(?i)<br\s*/?>|</(?:li|p|h[1-6]|div)>`)
var tags = regexp.MustCompile(`<[^>]+>`)
var spaces = regexp.MustCompile(`[ \t]+`)
var indent = regexp.MustCompile(`\n\s+`)

func htmlText(s string) string {
	s = breaks.ReplaceAllString(html.UnescapeString(s), "\n")
	s = spaces.ReplaceAllString(tags.ReplaceAllString(s, " "), " ")
	return strings.TrimSpace(indent.ReplaceAllString(s, "\n"))
}

func normalizedURL(s string) string {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil {
		return ""
	}
	u.Host = strings.ToLower(u.Host)
	if u.Port() == "80" && u.Scheme == "http" || u.Port() == "443" && u.Scheme == "https" {
		u.Host = u.Hostname()
	}
	u.Fragment = ""
	u.RawFragment = ""
	u.ForceQuery = false
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = strings.TrimRight(u.RawPath, "/")
	type pair struct{ key, value string }
	var pairs []pair
	for k, vs := range u.Query() {
		n := fold(k)
		if strings.HasPrefix(n, "utm_") || contains(n, "dclid", "fbclid", "gclid", "gbraid", "mc_cid", "mc_eid", "msclkid", "twclid", "wbraid") {
			continue
		}
		for _, v := range vs {
			pairs = append(pairs, pair{k, v})
		}
	}
	slices.SortFunc(pairs, func(a, b pair) int {
		if r := strings.Compare(fold(a.key), fold(b.key)); r != 0 {
			return r
		}
		return strings.Compare(a.value, b.value)
	})
	var q []string
	for _, p := range pairs {
		q = append(q, url.QueryEscape(p.key)+"="+url.QueryEscape(p.value))
	}
	u.RawQuery = strings.Join(q, "&")
	return u.String()
}
func genuine(id string) bool {
	s := fold(id)
	return !contains(s, "", "n/a", "na", "none", "null", "unknown") && !strings.HasPrefix(s, "http://") && !strings.HasPrefix(s, "https://")
}
func externalKey(source, id string) string {
	return "id:" + canonical(source) + ":" + norm.NFKC.String(strings.TrimSpace(id))
}
func (j Job) ProviderKey() string {
	if genuine(j.ID) {
		return externalKey(first(j.Source, j.Company, "unknown"), j.ID)
	}
	if s := normalizedURL(j.URL); s != "" {
		return "url:" + s
	}
	return "sha256:" + digest(compact([]string{canonical(j.Company), canonical(first(j.Source, "unknown")), canonical(j.Title), canonical(j.Location), ""}))
}
func (j Job) Key() (string, error) {
	eq := j.Equivalence
	if x := j.Raw["cross_source_equivalence"]; x != nil && eq == nil {
		m, ok := x.(Object)
		if !ok {
			return "", fmt.Errorf("malformed equivalence")
		}
		k, _ := m["kind"].(string)
		v, _ := m["value"].(string)
		eq = map[string]string{"kind": k, "value": v}
	}
	if eq == nil {
		return j.ProviderKey(), nil
	}
	kind, value := fold(eq["kind"]), strings.TrimSpace(eq["value"])
	if value == "" || canonical(j.Company) == "" {
		return "", fmt.Errorf("missing exact equivalence evidence")
	}
	switch kind {
	case "shared_requisition_id", "provider_global_id", "configured":
		value = norm.NFKC.String(value)
	case "canonical_apply_url", "first_party_job_url":
		value = normalizedURL(value)
		if !HTTPS(value) {
			return "", fmt.Errorf("invalid equivalent URL")
		}
	default:
		return "", fmt.Errorf("unreviewed equivalence")
	}
	return "equiv:" + kind + ":" + digest(compact([]string{canonical(j.Company), kind, value})), nil
}

func nonNil[T any](values []T) []T {
	if values == nil {
		return []T{}
	}
	return values
}

func (j Job) fields() Object {
	brands := unique(append(slices.Clone(j.Brands), labels(j.Raw["child_brands"], "")...)...)
	slices.SortFunc(brands, func(a, b string) int { return strings.Compare(fold(a), fold(b)) })
	if j.Raw == nil {
		j.Raw = Object{}
	}
	return Object{"job_id": j.ID, "company": j.Company, "title": j.Title, "location": j.Location, "url": j.URL, "updated_at": j.Updated, "source": j.Source, "departments": nonNil(j.Departments), "offices": nonNil(j.Offices), "description": null(j.Description), "raw_metadata": j.Raw, "source_scope": first(j.Scope, "default"), "cross_source_equivalence": j.Equivalence, "child_brands": brands}
}
