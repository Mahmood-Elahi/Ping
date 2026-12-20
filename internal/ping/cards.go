package ping

import (
	"net/url"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/andybalholm/cascadia"
)

// Registry selectors predate CSS's requirement to quote attribute values
// containing slashes and equals signs. Keep the accepted grammar small.
func listingSelector(css string) string {
	return re(`(\[[\w:.-]+[*^$]?=)([^"'\s\]]+)\]`).ReplaceAllString(css, `$1"$2"]`)
}
func validSelector(css string) bool {
	if css == ":self" {
		return true
	}
	if css == "" || strings.Count(css, ",") >= 8 {
		return false
	}
	stripped := re(`:(?:first-child|last-child|nth-child\([1-9]\d*\))`).ReplaceAllString(css, "")
	if strings.ContainsAny(stripped, ">()|\\") || strings.Contains(re(`\[[^\]]+\]`).ReplaceAllString(stripped, ""), ":") {
		return false
	}
	_, e := cascadia.ParseGroup(listingSelector(css))
	return e == nil
}
func listingID(pattern, link string) string {
	if pattern == "" {
		return ""
	}
	p := re(pattern)
	if p == nil {
		return ""
	}
	m := p.FindStringSubmatch(link)
	if len(m) > 1 {
		return m[1]
	}
	if len(m) == 1 {
		return m[0]
	}
	return ""
}
func urlID(link string) string {
	u, e := url.Parse(link)
	if e != nil {
		return ""
	}
	path := strings.TrimRight(u.Path, "/")
	segment := path[strings.LastIndex(path, "/")+1:]
	parts := re(`[-_]`).Split(segment, -1)
	slices.Reverse(parts)
	for _, part := range append(parts, segment) {
		if matches(`^[a-z0-9.:-]{3,100}$`, part) && (matches(`^\d+$`, part) || matches(`[a-z]`, part) && matches(`\d`, part)) {
			return part
		}
	}
	return ""
}
func urlTitle(link, id string) string {
	u, e := url.Parse(link)
	if e != nil || id == "" {
		return ""
	}
	path := strings.TrimRight(u.Path, "/")
	segment := path[strings.LastIndex(path, "/")+1:]
	suffix := "-" + id
	if len(segment) <= len(suffix) || !strings.EqualFold(segment[len(segment)-len(suffix):], suffix) {
		return ""
	}
	slug := segment[:len(segment)-len(suffix)]
	if !matches(`^[\pL\pN_%+.-]{1,240}$`, slug) {
		return ""
	}
	words := clean(re(`[-_+]+`).ReplaceAllString(slug, " "))
	if words == "" {
		return ""
	}
	r, n := utf8.DecodeRuneInString(words)
	return string(unicode.ToUpper(r)) + words[n:]
}

func cardText(nodes []*node) []string {
	var out []string
	for _, n := range nodes {
		out = append(out, clean(content(n)))
	}
	return out
}
func cardValues(n *node, selector string) []string {
	return unique(cardText(selectAll(n, listingSelector(selector)))...)
}
func (t Target) structural(card *node) bool {
	semantic := len(cardValues(card, t.TitleSelector)) != 0
	if len(cardValues(card, t.ExternalIDSelector)) > 0 || listingID(t.ExternalIDRegex, clean(content(card))) != "" {
		return false
	}
	for _, n := range append([]*node{card}, selectAll(card, "*")...) {
		if attr(n, t.ExternalIDAttribute) != "" {
			return false
		}
		for _, a := range n.Attr {
			if listingID(t.ExternalIDRegex, a.Val) != "" {
				return false
			}
			if contains(a.Key, "class", "id") && matches(`(?:^|\s)(job|job-card|job_title|job-title|opening|position|requisition|role|title|vacancy)(?:\s|$)`, a.Val) {
				semantic = true
			}
		}
		if t.AllowURLIDFallback && urlID(attr(n, first(t.ReferenceURLAttribute, "href"))) != "" {
			semantic = true
		}
	}
	return t.AllowStructuralLinklessCards || !semantic
}

type listingCard struct {
	scope, card *node
	links       []*node
}

func containing(n *node, containers map[*node]bool) *node {
	for ; n != nil; n = n.Parent {
		if containers[n] {
			return n
		}
	}
	return nil
}

// A configured container may wrap multiple postings, while a responsive
// posting may present several anchors. Stop walking up before an adjacent
// posting could contribute a title, location or stable identity.
func (t Target) listingCards(doc *node, pageURL string) ([]listingCard, error) {
	roots := map[*node]bool{}
	for _, n := range selectAll(doc, listingSelector(t.ListingSelector)) {
		roots[n] = true
	}
	if len(roots) == 0 {
		return nil, errSchema
	}
	type linkRef struct {
		a, card *node
		key     string
	}
	var refs []linkRef
	seen := map[*node]bool{}
	keys := map[*node]string{}
	refKey := first(t.ReferenceURLAttribute, "href")
	for _, card := range selectAll(doc, listingSelector(t.JobCardSelector)) {
		if containing(card, roots) == nil {
			continue
		}
		links := selectAll(card, listingSelector(t.DetailLinkSelector))
		if len(links) == 0 && !t.structural(card) {
			return nil, errIdentity
		}
		for _, a := range links {
			if seen[a] {
				continue
			}
			seen[a] = true
			key := canonicalJobURL(official(t, pageURL, attr(a, refKey)))
			if key == "" {
				return nil, errIdentity
			}
			refs = append(refs, linkRef{a, card, key})
			for n := a; n != nil; n = n.Parent {
				if prev := keys[n]; prev != "" && prev != key {
					keys[n] = "*"
				} else {
					keys[n] = key
				}
			}
		}
		if !roots[card] && keys[card] == "*" {
			return nil, errIdentity
		}
	}
	var records []listingCard
	index := map[*node]int{}
	for _, ref := range refs {
		scope := ref.a
		boundary := containing(scope, roots)
		narrow := scope == boundary && scope == ref.card
		if narrow {
			boundary = doc
		} else if scope != ref.card && keys[ref.card] != "*" {
			boundary = ref.card
		}
		for scope != boundary && scope.Parent != nil && keys[scope.Parent] == ref.key {
			if narrow && len(cardValues(scope, t.TitleSelector)) > 0 {
				break
			}
			scope = scope.Parent
		}
		if i, found := index[scope]; found {
			records[i].links = append(records[i].links, ref.a)
		} else {
			index[scope] = len(records)
			records = append(records, listingCard{scope, ref.card, []*node{ref.a}})
		}
	}
	return records, nil
}
func (t Target) cardJob(base string, record listingCard) (Job, error) {
	scope := record.scope
	if t.JobAttributionSelector != "" {
		values := cardValues(scope, t.JobAttributionSelector)
		p := re("^(?:" + t.JobAttributionRegex + ")$")
		if len(values) != 1 || p == nil || !p.MatchString(values[0]) || t.JobAttributionExcludeRegex != "" && re(t.JobAttributionExcludeRegex).MatchString(values[0]) {
			return Job{}, errRecord
		}
	}
	link := ""
	var labels []string
	for _, a := range record.links {
		raw := canonicalJobURL(official(t, base, attr(a, first(t.ReferenceURLAttribute, "href"))))
		if raw == "" || link != "" && link != raw {
			return Job{}, errIdentity
		}
		link = raw
		for _, key := range []string{"data-job-title", "aria-label", "title"} {
			labels = append(labels, attr(a, key))
		}
	}
	if link == "" {
		return Job{}, errIdentity
	}
	ids := unique(attr(record.card, t.ExternalIDAttribute), attr(scope, t.ExternalIDAttribute), listingID(t.ExternalIDRegex, link))
	if t.ExternalIDSelector != "" {
		values := cardValues(scope, t.ExternalIDSelector)
		if len(values) != 1 {
			return Job{}, errIdentity
		}
		ids = unique(append(ids, values[0])...)
	}
	if first(t.ExternalIDSelector, t.ExternalIDAttribute, t.ExternalIDRegex) == "" {
		ids = unique(urlID(link))
	}
	if len(ids) > 1 {
		return Job{}, errIdentity
	}
	id := first(ids...)
	if id == "" && t.AllowURLIDFallback {
		id = digest(link)[:24]
	}
	if id == "" {
		return Job{}, errIdentity
	}
	explicit := selectAll(scope, listingSelector(t.TitleSelector))
	if t.TitleSelector == ":self" {
		explicit = record.links
	}
	diag := Object{"candidate_link_count": len(record.links), "candidate_title_count": 0, "normalized_equivalent_title_count": 0, "stable_identity_candidates": ids, "listing_card_selector": t.JobCardSelector, "listing_container_selector": t.ListingSelector}
	title := ""
	for i, values := range [][]string{cardText(explicit), cardText(record.links), labels} {
		vals := unique(values...)
		if len(vals) > 1 {
			return Job{}, errRecord
		}
		if len(vals) == 1 {
			title = vals[0]
			n := 0
			for _, v := range values {
				if clean(v) != "" {
					n++
				}
			}
			diag["candidate_title_count"] = n
			diag["normalized_equivalent_title_count"] = 1
			diag["title_precedence"] = []string{"configured_title_selector", "canonical_link_text", "structured_link_attribute"}[i]
			break
		}
	}
	if title == "" {
		title = urlTitle(link, id)
		diag["title_precedence"] = "canonical_url_slug"
	}
	if title == "" {
		return Job{}, errRecord
	}
	locs := cardValues(scope, t.LocationSelector)
	if len(locs) == 0 {
		locs = unique(t.FixedLocation)
	}
	src := t.Family() + ":" + fold(first(t.Slug, host(t.ListingURL)))
	j := t.job(src, src+":"+id, title, strings.Join(locs, " | "), link)
	j.Offices = locs
	j.Updated = first(cardValues(scope, t.DateSelector)...)
	j.Departments = cardValues(scope, t.DepartmentSelector)
	j.Raw = Object{"platform": t.Family(), "endpoint_variant": t.EndpointVariant, "external_job_id": id, "work_modes": cardModes(locs, false), "listing_resolution": diag}
	return j, nil
}
func cardModes(locations []string, telecommute bool) []string {
	result := []string{}
	for _, v := range locations {
		if matches(`\b(remote|hybrid)\b`, v) || telecommute && matches(`\btelecommute\b`, v) {
			result = append(result, v)
		}
	}
	return result
}
func mergeCard(dst *Job, j Job) error {
	if dst.URL != j.URL || fold(dst.Title) != fold(j.Title) || dst.Location != "" && j.Location != "" && fold(dst.Location) != fold(j.Location) || dst.Updated != "" && j.Updated != "" && fold(dst.Updated) != fold(j.Updated) {
		return errIdentity
	}
	dst.Location = first(dst.Location, j.Location)
	dst.Updated = first(dst.Updated, j.Updated)
	dst.Departments = unique(append(dst.Departments, j.Departments...)...)
	dst.Offices = unique(append(dst.Offices, j.Offices...)...)
	return nil
}
