package ping

import (
	_ "embed"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// The two reviewed sets cover different markup repairs. Stage two takes
// precedence. Neither a host alone nor an employer name can select a repair.
//
//go:embed successfactors_recovery_profiles.json
var sfProfiles string

//go:embed successfactors_stage2_profiles.json
var sfStageTwo string

//go:embed successfactors_languages.json
var sfLanguages string

type sfProfile struct {
	mode      string
	search    string
	languages map[string]string
}

func (t Target) sfProfile() (sfProfile, error) {
	p := sfProfile{mode: "baseline", search: t.SearchURL}
	v := t.values()
	for _, k := range []string{"max_pages", "max_jobs", "max_response_bytes", "source_activation"} {
		delete(v, k)
	}
	sha := digest(asciiJSON(v))
	var firstSet Object
	var secondSet map[string]Object
	var languages map[string]map[string]string
	if !decode(sfProfiles, &firstSet) || integer(firstSet["schema_version"]) != 1 || !decode(sfStageTwo, &secondSet) || !decode(sfLanguages, &languages) {
		return p, errSchema
	}
	for name, profile := range secondSet {
		if name != t.Name && host(field(profile, "search_url")) == host(t.SearchURL) {
			return p, errIdentity
		}
	}
	if profile, ok := secondSet[t.Name]; ok {
		if sha == field(profile, "reviewed") {
			p.mode = "table"
			p.languages = languages[t.SearchURL]
			if m := obj(profile["language_menu"]); m != nil {
				p.languages = map[string]string{}
				for k, val := range m {
					p.languages[k] = str(val)
				}
			}
			return p, nil
		}
		if !contains(sha, field(profile, "baseline"), field(profile, "baseline_effective")) {
			return p, errIdentity
		}
	}
	for _, row := range array(firstSet["sources"]) {
		if canonical(field(row, "company")) != canonical(t.Name) {
			continue
		}
		for _, mode := range []string{"reviewed", "baseline"} {
			if sha == field(row, mode+".contract_sha256") && t.HealthKey() == field(row, mode+".source_config_key") {
				p.mode = mode
				return p, nil
			}
		}
		return p, errIdentity
	}
	return p, nil
}

const aeconSearch = "https://jobs.aecon.com/search/"

func (p sfProfile) destination(raw string, off int) (url.Values, error) {
	u, e := url.Parse(raw)
	if e != nil {
		return nil, errIdentity
	}
	q, e := url.ParseQuery(u.RawQuery)
	u.RawQuery = ""
	if e != nil || u.String() != p.search || q.Get("q") != "" || q.Get("locationsearch") != "" || (off != 0 || q.Has("startrow")) && q.Get("startrow") != strconv.Itoa(off) {
		return nil, errIdentity
	}
	aecon := p.mode == "table" && p.search == aeconSearch && (off != 0 || q.Has("searchby") || q.Has("d"))
	if aecon && (q.Get("searchby") != "location" || q.Get("d") != "10" || !q.Has("q") || q.Get("sortColumn") != "referencedate" || q.Get("sortDirection") != "desc") {
		return nil, errIdentity
	}
	for k, a := range q {
		if len(a) != 1 || !(contains(k, "q", "locationsearch", "startrow", "sortColumn", "sortDirection") || aecon && contains(k, "d", "searchby")) {
			return nil, errIdentity
		}
	}
	return q, nil
}
func (p sfProfile) languageLink(a *node, u url.URL, off int) bool {
	q, e := url.ParseQuery(u.RawQuery)
	u.RawQuery = ""
	if e != nil || u.String() != p.search || q.Get("startrow") != strconv.Itoa(off) || !q.Has("locale") || len(q["locale"]) != 1 {
		return false
	}
	if p.mode == "table" {
		lang := attr(a, "lang")
		if p.languages[lang] == "" || visible(a) != p.languages[lang] || len(a.Attr) != 3 || fold(attr(a, "role")) != "menuitem" || one(a, "*") != nil {
			return false
		}
		expected := url.Values{"q": {""}, "sortColumn": {"referencedate"}, "sortDirection": {"desc"}, "locale": {strings.ReplaceAll(lang, "-", "_")}, "startrow": {strconv.Itoa(off)}}
		if p.search == aeconSearch {
			expected.Set("searchby", "location")
			expected.Set("d", "10")
		}
		return q.Encode() == expected.Encode()
	}
	locale := map[string]string{"https://careers.pcl.com/search/": "en_US", "https://jobs.exxonmobil.com/search/": "de_DE"}[p.search]
	if locale == "" || q.Get("locale") != locale || matches(`next|[›»→▶⏭]|^>>?$`, visible(a)) {
		return false
	}
	for _, n := range append([]*node{a}, selectAll(a, "*")...) {
		for _, at := range n.Attr {
			if strings.HasPrefix(at.Key, "on") || contains(at.Key, "aria-labelledby", "aria-describedby") || contains(at.Key, "aria-label", "title", "alt", "class", "id", "rel") && matches(`next|[›»→▶⏭]`, at.Val) {
				return false
			}
		}
	}
	q.Del("locale")
	u.RawQuery = q.Encode()
	_, e = p.destination(u.String(), off)
	return e == nil
}
func (p sfProfile) tableNext(doc *node, off, width, end, total int) (string, error) {
	next := ""
	for _, a := range selectAll(doc, "a") {
		explicit := matches(`(?:^|\s)next(?:\s|$)`, attr(a, "rel")) || matches(`^next( page)?$`, visible(a)) || matches(`^next( page)?$`, attr(a, "aria-label"))
		href := attr(a, "href")
		if href == "" && (!explicit || attr(a, "aria-disabled") == "true") {
			continue
		}
		raw := absolute(p.search, href)
		u, e := url.Parse(raw)
		if e != nil {
			return "", errIdentity
		}
		q := u.Query()
		if !q.Has("startrow") {
			if explicit {
				return "", errConflict
			}
			continue
		}
		start := number(q.Get("startrow"))
		if start < 0 || q.Get("startrow") != strconv.Itoa(start) {
			return "", errSchema
		}
		if !explicit && p.languageLink(a, *u, off) {
			continue
		}
		if _, e = p.destination(raw, start); e != nil {
			return "", e
		}
		if explicit && start != off+width || end >= total && (start > off || explicit) {
			return "", errConflict
		}
		if start == off+width {
			if next != "" && next != raw {
				return "", errConflict
			}
			next = raw
		}
	}
	return next, nil
}

func successFactors(s *scan) error {
	t := s.Target
	u, e := url.Parse(t.SearchURL)
	if e != nil || !HTTPS(t.CareersURL) || !HTTPS(t.SearchURL) || u.Host != u.Hostname() || !strings.HasSuffix(u.Path, "/search/") || u.RawQuery != "" || u.Fragment != "" || t.ProtocolRequestBudget > 5000 || t.MaxPages > 20 {
		return errIdentity
	}
	profile, e := t.sfProfile()
	if e != nil {
		return e
	}
	if t.EndpointVariant == "rmk_columnized" {
		return sfColumnized(s)
	}
	if !contains(t.EndpointVariant, "rmk_table", "rmk_tile") {
		return errSchema
	}
	next := t.SearchURL
	var params Object
	width := 0
	table := t.EndpointVariant == "rmk_table"
	seen, seenJobs := map[string]bool{}, map[string]bool{}
	for off := 0; ; off += width {
		if off != 0 {
			if e := s.wait(s.ctx, 200*time.Millisecond); e != nil {
				return e
			}
		}
		if table {
			if _, e = profile.destination(next, off); e != nil {
				return e
			}
		}
		r, e := s.get(next, params)
		if e != nil {
			return e
		}
		if !hasType(r, "html") || strings.TrimSpace(r.body) == "" {
			return errSchema
		}
		if (off == 0 || table) && t.IdentityRegex != "" {
			if !matches(t.IdentityRegex, r.body) {
				return errIdentity
			}
			s.verified()
		}
		doc := document(r.body)
		var rows []sfRow
		var total int
		if table {
			rows, total, width, next, e = profile.table(doc, off, width)
		} else {
			rows, total, width, e = profile.tiles(doc, r.body, off, width, &next, &params)
		}
		if e != nil {
			return e
		}
		if total >= 0 {
			if e = s.total(total); e != nil {
				return e
			}
		}
		if s.Total == nil || off+len(rows) > *s.Total {
			return errConflict
		}
		if *s.Total > 20000 {
			return errLimit
		}
		for _, row := range rows {
			j, id, e := t.sfJob(row)
			if e != nil {
				return e
			}
			if seen[id] || seenJobs[j.ID] {
				return errMutation
			}
			seen[id], seenJobs[j.ID] = true, true
			if e = s.add(j); e != nil {
				return e
			}
		}
		if len(s.Jobs) == *s.Total {
			return nil
		}
		if len(rows) != width || next == "" {
			return errUnproven
		}
	}
}
