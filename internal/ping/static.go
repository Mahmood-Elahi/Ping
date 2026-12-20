package ping

import (
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	yycURL   = "https://yyc.careers/Opportunities"
	yycRegex = `^https://yyc\.careers/Opportunity\.aspx\?JobId=([0-9]+)$`
)

func (t Target) staticContract() error {
	if !HTTPS(t.ListingURL) || !contains(t.EndpointVariant, "server_rendered_cards", "server_rendered_links") || len(t.AllowedApplyHosts) == 0 || t.MaxResponseBytes > 4000000 {
		return errIdentity
	}
	explicit := t.PaginationURLTemplate != "" || t.NextPageSelector != ""
	if t.SinglePageCollection && explicit || t.PaginationContract == "reviewed_first_party_html" && !explicit {
		return errConflict
	}
	if t.PaginationURLTemplate != "" && (strings.Count(t.PaginationURLTemplate, "{page}") != 1 || !allowed(t.pageURL(1), host(t.ListingURL))) {
		return errIdentity
	}
	for _, css := range []string{t.ListingSelector, t.JobCardSelector, t.TitleSelector, t.DetailLinkSelector} {
		if !validSelector(css) {
			return errSchema
		}
	}
	for _, css := range []string{t.LocationSelector, t.DateSelector, t.DepartmentSelector, t.NextPageSelector, t.EmptySelector, t.ExternalIDSelector, t.JobAttributionSelector} {
		if css != "" && !validSelector(css) {
			return errSchema
		}
	}
	for _, name := range []string{t.ExternalIDAttribute, t.ReferenceURLAttribute} {
		if name != "" && !matches(`^[a-z_:][a-z0-9_.:-]*$`, name) {
			return errSchema
		}
	}
	for _, pattern := range []string{t.ExternalIDRegex, t.JobAttributionRegex, t.JobAttributionExcludeRegex, t.IdentityRegex} {
		if pattern != "" && (utf8.RuneCountInString(pattern) > 240 || re(pattern) == nil || strings.Contains(pattern, "(?P") || strings.Contains(pattern, "(?<")) {
			return errSchema
		}
	}
	if t.JobAttributionSelector == "" && t.JobAttributionRegex != "" || t.JobAttributionSelector != "" && t.JobAttributionRegex == "" || first(t.ExternalIDAttribute, t.ExternalIDSelector, t.ExternalIDRegex) == "" && !t.AllowURLIDFallback {
		return errIdentity
	}
	if t.countedHTML() {
		if countedHashes[t.Name] != digest(asciiJSON(t.values())) {
			return errIdentity
		}
		return nil
	}
	pages, jobs := 2, 20
	if t.PaginationContract == "reviewed_first_party_html" {
		pages, jobs = 50, 1000
	}
	if t.MaxPages < 1 || t.MaxPages > pages || t.MaxJobs < 1 || t.MaxJobs > jobs {
		return errLimit
	}
	return nil
}
func (t Target) pageURL(n int) string {
	return strings.Replace(t.PaginationURLTemplate, "{page}", strconv.Itoa(n), 1)
}
func staticHTML(s *scan) error {
	t := s.Target
	if e := t.staticContract(); e != nil {
		return e
	}
	if t.countedHTML() {
		return countedHTML(s)
	}
	if t.ListingURL == yycURL && t.Name == "YYC Calgary Airport Authority" {
		if t.SourceScope != "default" || t.InventoryAuthority != "discovery_only" || t.EndpointVariant != "server_rendered_links" || t.ExternalIDRegex != yycRegex {
			return errIdentity
		}
		return yyc(s)
	}
	return s.staticListings(t, func(raw string) (response, error) { return s.get(raw, nil) })
}
func yyc(s *scan) error {
	r, e := s.get(yycURL, nil)
	if e != nil {
		return e
	}
	doc := document(r.body)
	if s.Truncated || fold(text(doc, "title")) != "opportunitiesyyc careers page" || !strings.Contains(strings.Join(cardValues(doc, "section#page p"), " "), "Calgary Airport Authority") {
		return errIdentity
	}
	var section *node
	for _, h := range selectAll(doc, "section#page h2") {
		if clean(content(h)) != "Current Opportunities" {
			continue
		}
		for n := h.NextSibling; n != nil; n = n.NextSibling {
			if n.Data == "div" {
				if section != nil {
					return errIdentity
				}
				section = n
				break
			}
		}
	}
	seen := map[string]bool{}
	for _, a := range selectAll(section, "a[data-job-id]") {
		id := capture(yycRegex, absolute(yycURL, attr(a, "href")))
		if id == "" || attr(a, "data-job-id") != "Req #"+id || seen[id] {
			return errIdentity
		}
		seen[id] = true
		j, e := s.Target.cardJob(yycURL, listingCard{a, a, []*node{a}})
		if e != nil {
			return e
		}
		if len(s.Jobs) < s.Target.MaxJobs {
			if e = s.add(j); e != nil {
				return e
			}
		}
	}
	if len(s.Jobs) == 0 {
		return errSchema
	}
	s.verified()
	return errUnproven
}

func (t Target) marker(doc *node) bool {
	pattern := re(t.IdentityRegex)
	if t.IdentityRegex == "" {
		pattern = re(`(?i)(?:^|[^\pL\pN_])(` + regexp.QuoteMeta(t.Name) + `)(?:$|[^\pL\pN_])`)
	}
	if pattern == nil {
		return false
	}
	for _, h := range selectAll(doc, "h1,title") {
		for _, match := range pattern.FindAllStringSubmatch(clean(content(h)), -1) {
			v := match[0]
			if t.IdentityRegex == "" {
				v = match[1]
			}
			if !contains(fold(v), "", "jobs", "search jobs", "job search") {
				return true
			}
		}
	}
	return false
}

func (s *scan) staticListings(t Target, get func(string) (response, error)) error {
	next := t.ListingURL
	ceiling := 1
	if t.PaginationURLTemplate != "" || t.NextPageSelector != "" {
		ceiling = t.MaxPages + 1
	}
	limit := 20000
	if t.PaginationContract == "reviewed_first_party_html" {
		limit = t.MaxJobs
	}
	seen := map[string]int{}
	urls := map[string]string{}
	pageURLs := map[string]bool{}
	for page := 1; page <= ceiling; page++ {
		if t.PaginationURLTemplate != "" {
			next = t.pageURL(page)
		}
		if pageURLs[next] {
			return errLoop
		}
		pageURLs[next] = true
		r, e := get(next)
		if e != nil {
			return e
		}
		if !hasType(r, "html") || strings.TrimSpace(r.body) == "" {
			return errSchema
		}
		doc := document(r.body)
		if rejectedPage(doc) {
			return errBlocked
		}
		if t.Family() == "browser_rendered_html" {
			s.verified()
		} else if t.EndpointVariant == "server_rendered_cards" {
			if !t.marker(doc) {
				s.ScopeUnproven = true
			} else if !s.ScopeUnproven {
				s.verified()
			}
		}
		p, e := readHTMLPage(doc, page)
		if e != nil {
			return e
		}
		if p.total >= 0 {
			if e = s.total(p.total); e != nil {
				return e
			}
		} else if s.Declared {
			return errConflict
		}
		jobs, complete, e := t.structuredJobs(doc, next)
		if e != nil {
			return e
		}
		if jobs != nil || complete {
			if page != 1 {
				return errConflict
			}
			if !complete {
				limit = t.MaxJobs
			}
			for _, j := range jobs {
				if len(s.Jobs) >= limit {
					return errLimit
				}
				if e = s.add(j); e != nil {
					return e
				}
			}
			if s.Truncated {
				return errLimit
			}
			if yes(p.more) {
				return errConflict
			}
			if !complete {
				return errUnproven
			}
			s.atomic()
			return nil
		}
		records, e := t.listingCards(doc, next)
		if e != nil {
			return e
		}
		if len(records) == 0 {
			if yes(p.more) || p.total >= 0 && p.total != len(s.Jobs) {
				return errConflict
			}
			if one(doc, listingSelector(t.EmptySelector)) != nil || no(p.more) || p.total == 0 {
				s.end("configured_empty_state")
				return nil
			}
			// Structural rows (e.g. a table header) are distinct from an empty shell.
			if one(doc, listingSelector(t.JobCardSelector)) != nil {
				s.end("structural_non_job_rows")
				return nil
			}
			if page == 1 {
				return errSchema
			}
			return errUnproven
		}
		before := len(s.Jobs)
		for _, record := range records {
			j, e := t.cardJob(next, record)
			if e == errRecord {
				s.Rejected++
				continue
			}
			if e != nil {
				return e
			}
			if prior, ok := urls[j.URL]; ok && prior != j.ID {
				return errIdentity
			}
			if prior, ok := seen[j.ID]; ok {
				if e = mergeCard(&s.Jobs[prior], j); e != nil {
					return e
				}
				if prior < before {
					return errLoop
				}
				continue
			}
			if len(s.Jobs) >= limit {
				return errLimit
			}
			urls[j.URL] = j.ID
			seen[j.ID] = len(s.Jobs)
			if e = s.add(j); e != nil {
				return e
			}
		}
		if len(s.Jobs) == before {
			return errRecord
		}
		if s.Rejected > 0 {
			s.Truncated = true
			return nil
		}
		if s.Truncated {
			return errLimit
		}
		if p.end >= 0 && p.end != len(s.Jobs) {
			return errConflict
		}
		var link string
		if t.NextPageSelector != "" {
			link, e = nextListing(t, next, selectAll(doc, listingSelector(t.NextPageSelector)))
			if e != nil {
				return e
			}
		}
		more := yes(p.more) || link != ""
		if p.total >= 0 {
			if p.total < len(s.Jobs) || p.total == len(s.Jobs) && more || p.total > len(s.Jobs) && no(p.more) {
				return errConflict
			}
			if p.total == len(s.Jobs) {
				return nil
			}
		}
		if no(p.more) {
			if more {
				return errConflict
			}
			s.end("explicit_terminal_page")
			return nil
		}
		if t.SinglePageCollection {
			if more {
				return errConflict
			}
			s.atomic()
			s.Stop = "configured_single_page_collection"
			return nil
		}
		if t.PaginationURLTemplate == "" {
			if t.NextPageSelector == "" {
				if more {
					return errConflict
				}
				return errUnproven
			}
			if link == "" {
				if more {
					return errUnproven
				}
				s.end("no_next_page")
				return nil
			}
			next = link
		}
		if len(s.Jobs) >= limit {
			return errLimit
		}
		if page < ceiling {
			if e = s.wait(s.ctx, 100*time.Millisecond); e != nil {
				return e
			}
		}
	}
	return errLimit
}
