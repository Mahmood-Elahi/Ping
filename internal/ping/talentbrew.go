package ping

import (
	"net/url"
	"strings"
	"time"
)

type htmlPage struct {
	total, current, last, end int
	more                      *bool
}

func (p *htmlPage) setTotal(n int) error {
	if n < 0 {
		return errSchema
	}
	if p.total >= 0 && n != p.total {
		return errConflict
	}
	p.total = n
	return nil
}
func (p *htmlPage) setPages(page, current, last int) error {
	if page != current || last < current || p.last > 0 && p.last != last || p.more != nil && *p.more != (page < last) {
		return errConflict
	}
	p.current, p.last = current, last
	p.more = ptr(page < last)
	return nil
}

// Pagination claims apply only to a listing's summary or pager.
func readHTMLPage(doc *node, page int) (htmlPage, error) {
	more, e := htmlMore(doc, page)
	p := htmlPage{total: -1, end: -1, more: more}
	if e != nil {
		return p, e
	}
	for _, n := range selectAll(doc, "[class]") {
		if !matches(`pagination|paging|results?-count|job-count|summary`, attr(n, "class")) {
			continue
		}
		for _, k := range []string{"data-total", "data-total-count", "data-result-count", "data-results-count"} {
			if hasAttr(n, k) {
				if e = p.setTotal(number(strings.ReplaceAll(attr(n, k), ",", ""))); e != nil {
					return p, e
				}
			}
		}
		s := strings.ReplaceAll(visible(n), ",", "")
		if m := re(`(?i)\bpage\s+(\d+)\s*(?:of|/)\s*(\d+)\b`).FindStringSubmatch(s); len(m) > 0 {
			if e = p.setPages(page, number(m[1]), number(m[2])); e != nil {
				return p, e
			}
		}
		if m := re(`(?i)\b(\d+)\s*[-–]\s*(\d+)\s+of\s+(\d+)\b`).FindStringSubmatch(s); len(m) > 0 {
			end := number(m[2])
			if e = p.setTotal(number(m[3])); e != nil {
				return p, e
			}
			if end > p.total || number(m[1]) > end || p.end >= 0 && p.end != end {
				return p, errConflict
			}
			p.end = end
		} else if matches(`\S+\s*[-–]\s*\S+\s+of\s+\S+`, s) {
			return p, errSchema
		}
		for _, m := range re(`(?i)\b(\d+)\s+(?:matching\s+)?(?:jobs?|results?)\b(\s+per\s+page\b)?`).FindAllStringSubmatch(s, -1) {
			if m[2] == "" {
				if e = p.setTotal(number(m[1])); e != nil {
					return p, e
				}
			}
		}
	}
	if p.end >= 0 && p.more != nil && (*p.more != (p.end < p.total)) {
		return p, errConflict
	}
	return p, nil
}

func talentBrewCounts(doc *node, p *htmlPage, page, width, size int) (int, error) {
	roots := selectAll(doc, "#search-results")
	if len(roots) > 1 {
		return 0, errSchema
	}
	var values []int
	if len(roots) == 1 {
		for _, key := range []string{"data-total-job-results", "data-total-results", "data-current-page", "data-total-pages", "data-records-per-page"} {
			if !hasAttr(roots[0], key) {
				continue
			}
			raw := attr(roots[0], key)
			if !matches(`^\d+$`, raw) || number(raw) < 0 {
				return 0, errSchema
			}
			values = append(values, number(raw))
		}
	}
	if len(values) == 0 && width <= 0 {
		return 0, nil
	}
	if len(values) != 5 || values[4] < 1 {
		return 0, errSchema
	}
	if e := p.setTotal(values[0]); e != nil {
		return 0, e
	}
	if e := p.setTotal(values[1]); e != nil {
		return 0, e
	}
	if e := p.setPages(page, values[2], values[3]); e != nil {
		return 0, e
	}
	w := values[4]
	if width >= 0 && w != width || p.last != max(1, 1+(p.total-1)/w) || size != min(w, p.total-(page-1)*w) {
		return 0, errConflict
	}
	if p.end >= 0 && p.end != (page-1)*w+size {
		return 0, errConflict
	}
	return w, nil
}

func (t Target) talentCard(base string, a *node) (Job, error) {
	collect := func(css string) []string {
		var values []string
		for _, n := range selectAll(a, css) {
			values = append(values, strings.TrimPrefix(strings.TrimPrefix(clean(content(n)), "Location:"), "Category:"))
		}
		return unique(values...)
	}
	id := attr(a, "data-job-id")
	title := text(a, "h2")
	link := official(t, base, attr(a, "href"))
	u, e := url.Parse(link)
	if e != nil || !matches(`^\d+$`, id) || !strings.HasSuffix(strings.TrimRight(u.Path, "/"), "/"+id) {
		return Job{}, errIdentity
	}
	offices := collect(".job-location,.section29__result-location")
	if title == "" || len(offices) == 0 {
		return Job{}, errRecord
	}
	src := "talentbrew:" + host(t.ListingURL)
	j := t.job(src, src+":"+id, title, strings.Join(offices, " | "), link)
	j.Offices = offices
	j.Departments = collect(".job-category,.section29__result-category")
	j.Updated = first(collect(".job-date-posted,.section29__result-date")...)
	j.Raw = Object{"platform": "talentbrew", "endpoint_variant": t.EndpointVariant, "external_job_id": id}
	return j, nil
}

func nextListing(t Target, base string, links []*node) (string, error) {
	next := ""
	for _, link := range links {
		if disabled(link) {
			continue
		}
		dest := absolute(base, attr(link, "href"))
		if !allowed(dest, host(t.ListingURL)) {
			return "", errIdentity
		}
		if next != "" && next != dest {
			return "", errConflict
		}
		next = dest
	}
	return next, nil
}
func talentBrew(s *scan) error {
	t := s.Target
	if t.EndpointVariant != "search_results_data_job_id_v1" || t.IdentityRegex == "" || official(t, t.ListingURL, t.ListingURL) == "" || t.MaxPages > 2 || t.MaxJobs > 20 || t.MaxResponseBytes > 4000000 {
		return errIdentity
	}
	raw, width := t.ListingURL, -1
	visited, seen := map[string]bool{}, map[string]bool{}
	for page := 1; ; page++ {
		if visited[raw] {
			return errLoop
		}
		visited[raw] = true
		r, e := s.get(raw, nil)
		if e != nil {
			return e
		}
		doc := document(r.body)
		if rejectedPage(doc) {
			return errBlocked
		}
		if !hasType(r, "html") || !matches(t.IdentityRegex, clean(content(doc))) {
			return errIdentity
		}
		s.verified()
		p, e := readHTMLPage(doc, page)
		if e != nil {
			return e
		}
		cards := map[string]Job{}
		var order []string
		for _, a := range selectAll(doc, `#search-results a[data-job-id],#search-results-list a[data-job-id],#search-results a[href^="/job/"],#search-results-list a[href^="/job/"]`) {
			j, e := t.talentCard(raw, a)
			if e != nil {
				return e
			}
			if prev, exists := cards[j.ID]; exists {
				if compact(j) != compact(prev) {
					return errRecord
				}
				continue
			}
			if seen[j.ID] {
				return errLoop
			}
			cards[j.ID] = j
			seen[j.ID] = true
			order = append(order, j.ID)
		}
		if len(cards) == 0 {
			return errSchema
		}
		width, e = talentBrewCounts(doc, &p, page, width, len(cards))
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
		for _, k := range order {
			if e = s.add(cards[k]); e != nil {
				return e
			}
		}
		raw, e = nextListing(t, raw, selectAll(doc, "a.next[href]"))
		if e != nil {
			return e
		}
		if p.end >= 0 && p.end != len(s.Jobs) || p.total >= 0 && (len(s.Jobs) > p.total || (len(s.Jobs) < p.total) != (raw != "")) || p.more != nil && *p.more != (raw != "") {
			return errConflict
		}
		if raw == "" {
			s.end("no_next_page")
			return nil
		}
		if e = s.wait(s.ctx, 100*time.Millisecond); e != nil {
			return e
		}
	}
}
