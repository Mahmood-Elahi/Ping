package ping

import (
	"net/url"
	"slices"
	"strings"
	"time"
)

func hasAttr(n *node, k string) bool {
	if n != nil {
		for _, a := range n.Attr {
			if a.Key == k {
				return true
			}
		}
	}
	return false
}
func disabled(n *node) bool {
	return hasAttr(n, "disabled") || fold(attr(n, "aria-disabled")) == "true" || slices.Contains(strings.Fields(fold(attr(n, "class"))), "disabled")
}

// Distinguish a missing control from an observed end, including conflicts
// between the page counter and the link actually offered by the server.
func htmlMore(root *node, page int) (*bool, error) {
	var state *bool
	observe := func(more bool) bool {
		if state != nil && *state != more {
			return false
		}
		state = ptr(more)
		return true
	}
	for _, a := range selectAll(root, "a,button,link,[disabled],[aria-disabled=true],.disabled") {
		if !matches(`(?:^|\s)next(?:\s|$)|load-more`, attr(a, "class")+" "+attr(a, "rel")) && !matches("next|load more", attr(a, "aria-label")) && !matches("^(next|load more)$", visible(a)) {
			continue
		}
		if !observe(!disabled(a)) {
			return nil, errConflict
		}
	}
	for _, n := range selectAll(root, `[class*="pagination"],[class*="paging"]`) {
		m := re(`(?i)\bpage\s+(\d+)\s*(?:of|/)\s*(\d+)\b`).FindStringSubmatch(visible(n))
		if len(m) > 0 && (number(m[1]) != page || number(m[2]) < page || !observe(page < number(m[2]))) {
			return nil, errConflict
		}
	}
	return state, nil
}
func attributeTotal(root *node, key string) (int, error) {
	n := -1
	if key == "" {
		return n, nil
	}
	for _, c := range selectAll(root, "["+key+"]") {
		val := strings.ReplaceAll(attr(c, key), ",", "")
		if !matches(`^\d+$`, val) || number(val) < 0 {
			return -1, errSchema
		}
		if n >= 0 && n != number(val) {
			return -1, errConflict
		}
		n = number(val)
	}
	return n, nil
}
func legacyMore(doc *node, page int, more *bool) (*bool, error) {
	current := selectAll(doc, `a.selected[href*="pr="]`)
	if len(current) > 1 {
		return nil, errSchema
	}
	if len(current) == 1 {
		m := re(`(?i)^Page\s+(\d+)\s+of\s+(\d+)\s*,?\s*Current Page$`).FindStringSubmatch(visible(current[0]))
		if len(m) == 0 || number(m[1]) != page || number(m[2]) < page || more != nil && *more != (page < number(m[2])) {
			return nil, errConflict
		}
		more = ptr(page < number(m[2]))
	}
	h := selectAll(doc, ".iCIMS_SearchResultsHeader h2.iCIMS_SubHeader_Jobs")
	if page == 1 && len(h) == 1 && visible(h[0]) == "Search Results Page 1 of 1" {
		if yes(more) || one(doc, `[rel~="next"]`) != nil {
			return nil, errConflict
		}
		return ptr(false), nil
	}
	return more, nil
}
func (t Target) portalPage(doc *node) ([]*node, int, error) {
	css := ""
	key := "data-total-job-results"
	var required string
	switch t.EndpointVariant {
	case "avature_portal_html":
		css = `article[class*="article--result"],article[class*="article--card"]`
	case "avature_aem_html":
		css = ".job-search-tile"
		required = `a[class*="job-search-tile__url"]`
		key = "data-total-results"
	case "icims_legacy_portal_html":
		css = "li.iCIMS_JobCardItem"
		key = ""
	case "avature_radancy_html", "icims_radancy_html":
		css = `li[class*="search-results-list__list-item"],li.job-card,li[data-intuit-jobid]`
		required = `a[data-job-id][href*="/job/"]`
		if t.Family() == "icims" {
			key = "data-results-count"
			roots := selectAll(doc, "#search-results-jobs")
			if len(roots) > 1 {
				return nil, -1, errSchema
			}
			if len(roots) == 1 {
				raw := strings.ReplaceAll(attr(roots[0], key), ",", "")
				if !matches(`^\d+$`, raw) || number(raw) < 0 {
					return nil, -1, errSchema
				}
				return selectAll(roots[0], css), number(raw), nil
			}
		}
	default:
		return nil, -1, errSchema
	}
	n, e := attributeTotal(doc, key)
	cards := selectAll(doc, css)
	if required != "" {
		cards = slices.DeleteFunc(cards, func(c *node) bool { return one(c, required) == nil })
	}
	return cards, n, e
}
func portal(s *scan) error {
	t := s.Target
	avature := t.Family() == "avature"
	legacy := t.EndpointVariant == "icims_legacy_portal_html"
	if !strings.HasPrefix(t.EndpointVariant, t.Family()+"_") || len(t.AllowedApplyHosts) == 0 || !matches(`^[a-z0-9][a-z0-9_.-]{0,127}$`, t.BoardID) || !avature && !matches(`^[a-z0-9][a-z0-9_.-]{0,127}$`, t.Tenant) || t.MaxPages > 2 || t.MaxJobs > 20 || t.PageSize > 50 || avature && t.PageSize > 20 {
		return errIdentity
	}
	if t.EndpointVariant == "icims_jibe_api" {
		return jibe(s)
	}
	u, e := url.Parse(t.SearchURL)
	if e != nil || u.Fragment != "" || matches("login|signin|session", u.Path) || legacy && !strings.HasSuffix(strings.TrimSuffix(u.Path, "/"), "/jobs/search") {
		return errIdentity
	}
	size := t.PageSize
	if avature && slices.Contains([]int{4, 10, 12, 15}, size) {
		size = 20
	}
	probe := false
	seen := map[string]Job{}
	for page, off := 1, 0; ; page++ {
		if page > 1 {
			if e := s.wait(s.ctx, 200*time.Millisecond); e != nil {
				return e
			}
		}
		p := Object{"p": page}
		switch t.EndpointVariant {
		case "avature_portal_html":
			p = Object{"jobOffset": off, "jobRecordsPerPage": size}
		case "avature_aem_html":
			p = Object{"ref": "search", "search": "getAllJobs", "start": off, "rows": size}
		case "icims_legacy_portal_html":
			p = Object{"ss": "1", "in_iframe": "1", "searchRelation": "keyword_all", "pr": page - 1, "schemaId": "", "o": ""}
		}
		for k := range p {
			if u.Query().Has(k) {
				return errIdentity
			}
		}
		r, e := s.get(t.SearchURL, p)
		if e != nil {
			return e
		}
		if !hasType(r, "html") || !matches(`<[a-z]`, r.body) {
			return errSchema
		}
		doc := document(r.body)
		if matches(`access denied|verify you are human|unauthorized|cloudflare ray id|captcha|sign in to continue`, visible(doc)) {
			return errBlocked
		}
		cards, n, e := t.portalPage(doc)
		if e != nil {
			return e
		}
		if n >= 0 {
			if e = s.total(n); e != nil {
				return e
			}
		} else if s.Declared {
			return errMutation
		}
		more, e := htmlMore(doc, page)
		if e != nil {
			return e
		}
		if legacy {
			more, e = legacyMore(doc, page, more)
			if e != nil {
				return e
			}
		}
		zero := matches(`\b(0|no) (jobs|results|positions)( found)?\b`, visible(doc)) || legacy && one(doc, ".iCIMS_JobSearchNoResults") != nil
		if len(cards) == 0 {
			if n > off || yes(more) {
				return errConflict
			}
			if page == 1 && !zero && (n != 0 || t.EndpointVariant == "avature_portal_html") {
				return errSchema
			}
			if page > 1 && !avature && !no(more) && (!legacy || s.Rejected > 0 || one(doc, ".iCIMS_JobsList,.iCIMS_JobsTable,.iCIMS_JobSearchResults") == nil) {
				return errUnproven
			}
			if avature || off > 0 {
				s.verified()
			}
			s.end("natural_terminal_empty_page")
			return nil
		}
		if zero || n == 0 {
			return errConflict
		}
		if probe {
			return errUnproven
		}
		added := 0
		for _, card := range cards {
			j, e := t.portalJob(card)
			if e != nil {
				s.Rejected++
				continue
			}
			if prev, ok := seen[j.ID]; ok {
				if prev.URL != j.URL || prev.Title != j.Title {
					return errRecord
				}
				return errMutation
			}
			seen[j.ID] = j
			if e = s.add(j); e != nil {
				return e
			}
			added++
		}
		if added == 0 {
			return errRecord
		}
		off += len(cards)
		s.verified()
		if n >= 0 {
			if off > n || more != nil && *more != (off < n) {
				return errConflict
			}
			if n == off {
				return nil
			}
			if page*t.PageSize >= n {
				return errUnproven
			}
		} else if no(more) {
			s.end("explicit_next_page_exhausted")
			return nil
		} else if more == nil && len(cards) < size {
			if avature {
				s.end("natural_terminal_short_page")
				return nil
			}
			if !legacy || s.Rejected > 0 {
				return errUnproven
			}
			probe = true
		}
	}
}
