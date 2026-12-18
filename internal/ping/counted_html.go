package ping

import (
	"net/url"
	"strings"
)

var countedHashes = map[string]string{
	"Applied Materials": "6fe0790890aa73a749ba6fa960d96c728a206576b22b9191a8cc3ec28ff32b2d",
	"BlackRock":         "36eb5942218e0d90ec879a2b9ab4eee8dd5b556c3272cbf56c1e1ce69caf3604",
	"Chevron":           "4949acf2065e7fd85a015cfbea4cf47acb215a0a3e0d01ae8da9f2b960e9f131",
	"Etsy":              "c4d3dc74e574081c94e798ba987cf9e09eb9f1410ee6dbcbdc23639d1ed91971",
}

func (t Target) countedHTML() bool {
	return t.PaginationContract == "radancy_counted_pages" || t.Name == "Etsy" && t.MaxPages > 2
}

type countedPage struct {
	jobs         []Job
	width, total int
	final        bool
	signature    string
}

func countedHTML(s *scan) error {
	t := s.Target
	ids, urls := map[string]bool{}, map[string]bool{}
	var sig string
	width := -1
	for page := 1; page <= t.MaxPages; page++ {
		p, e := s.countedPage(page, width, len(s.Jobs))
		if e != nil {
			return e
		}
		if page == 1 {
			sig = p.signature
		}
		width = p.width
		if e = s.total(p.total); e != nil {
			return e
		}
		for _, j := range p.jobs {
			if ids[j.ID] || urls[j.URL] {
				return errMutation
			}
			ids[j.ID], urls[j.URL] = true, true
		}
		if len(s.Jobs)+len(p.jobs) > t.MaxJobs {
			return errLimit
		}
		s.verified()
		s.Jobs = append(s.Jobs, p.jobs...)
		if p.final {
			if page > 1 || t.Name == "Etsy" {
				observed, e := s.countedPage(1, width, 0)
				if e != nil {
					return e
				}
				if observed.signature != sig {
					return errMutation
				}
			}
			return nil
		}
	}
	return errLimit
}
func (s *scan) countedPage(page, width, off int) (countedPage, error) {
	t := s.Target
	raw := t.pageURL(page)
	var p countedPage
	r, e := s.get(raw, nil)
	if e != nil {
		return p, e
	}
	if s.Truncated || !hasType(r, "html") {
		return p, errSchema
	}
	doc := document(r.body)
	cards, e := t.listingCards(doc, raw)
	if e != nil || len(cards) == 0 {
		return p, errSchema
	}
	var sequence [][2]string
	for _, card := range cards {
		j, e := t.cardJob(raw, card)
		if e != nil {
			return p, e
		}
		p.jobs = append(p.jobs, j)
		sequence = append(sequence, [2]string{j.ID, j.URL})
	}
	if t.Name == "Etsy" {
		total, pages, e := etsyRange(doc, raw, off, p.jobs)
		if e != nil {
			return p, e
		}
		p.total = total
		p.final = off+len(p.jobs) == total
		if !p.final && !pages[page+1] {
			return p, errConflict
		}
		for n := range pages {
			if p.final && n > page {
				return p, errConflict
			}
		}
		p.signature = compact([]any{total, pages, sequence})
		return p, nil
	}
	if text(doc, "title") != "Search our Job Opportunities at "+t.Name {
		return p, errIdentity
	}
	var publishers []string
	for _, n := range selectAll(doc, `meta[property="og:site_name"]`) {
		name := fold(attr(n, "content"))
		if !contains(name, fold(t.Name), fold(t.Name)+" careers", "careers at "+fold(t.Name)) {
			return p, errIdentity
		}
		publishers = append(publishers, attr(n, "content"))
	}
	board := map[string]string{"Applied Materials": "95", "BlackRock": "45831", "Chevron": "38138"}[t.Name]
	var links [][2]string
	providerIDs := map[string]bool{}
	for _, a := range selectAll(doc, "#search-results a[data-job-id]") {
		id, href := attr(a, "data-job-id"), attr(a, "href")
		u, e := url.Parse(absolute(t.ListingURL, href))
		if e != nil || !allowed(u.String(), host(t.ListingURL)) || u.RawQuery != "" || u.Fragment != "" || !matches(`^\d+$`, id) || capture(`^/(?:en/)?job/[^/]+/[^/]+/`+board+`/(\d+)/?$`, u.Path) != id || providerIDs[id] {
			return p, errIdentity
		}
		links = append(links, [2]string{id, href})
		providerIDs[id] = true
	}
	if len(links) != len(p.jobs) {
		return p, errConflict
	}
	for i, j := range p.jobs {
		id := field(j.Raw, "external_job_id")
		if !providerIDs[id] || !strings.HasSuffix(j.URL, "/"+id) {
			return p, errIdentity
		}
		for _, a := range cards[i].links {
			if attr(a, "data-job-id") != id {
				return p, errIdentity
			}
		}
	}
	counters, e := readHTMLPage(doc, page)
	if e != nil {
		return p, e
	}
	width, e = talentBrewCounts(doc, &counters, page, width, len(p.jobs))
	if e != nil || width < 1 {
		return p, errConflict
	}
	p.total, p.width, p.final = counters.total, width, page == counters.last
	p.signature = compact([]any{publishers, links, counters.total, width, counters.last, counters.end, counters.more})
	return p, nil
}
func etsyRange(doc *node, raw string, off int, jobs []Job) (int, map[int]bool, error) {
	if text(doc, "title") != "Search Page" || !allowed(raw, "careers.etsy.com") {
		return 0, nil, errIdentity
	}
	total := -1
	for _, n := range selectAll(doc, "[aria-live]") {
		m := re(`(?i)^Displaying\s+(\d+)\s*[-–]\s*(\d+)\s+of\s+(\d+)\s+in total$`).FindStringSubmatch(strings.ReplaceAll(visible(n), ",", ""))
		if len(m) == 0 {
			continue
		}
		if number(m[1]) != off+1 || number(m[2]) != off+len(jobs) || total != -1 && total != number(m[3]) {
			return 0, nil, errConflict
		}
		total = number(m[3])
	}
	if total < off+len(jobs) {
		return 0, nil, errConflict
	}
	for _, j := range jobs {
		u, e := url.Parse(j.URL)
		if e != nil || !allowed(j.URL, "careers.etsy.com") || !matches(`^/jobs/[^/]+/?$`, u.Path) {
			return 0, nil, errIdentity
		}
	}
	pages := map[int]bool{}
	for _, a := range selectAll(doc, "a[href]") {
		if !matches(`^(?:\d+|[‹›»«]|next|previous)$`, visible(a)) && !matches(`\bnext\b`, attr(a, "rel")) {
			continue
		}
		u, e := url.Parse(absolute(raw, attr(a, "href")))
		if e != nil || !allowed(u.String(), "careers.etsy.com") || u.Path != "/jobs/search" || u.Fragment != "" {
			return 0, nil, errIdentity
		}
		if u.RawQuery == "" {
			pages[1] = true
			continue
		}
		val := number(capture(`^page=([1-9]\d*)$`, u.RawQuery))
		if val < 1 {
			return 0, nil, errIdentity
		}
		pages[val] = true
	}
	return total, pages, nil
}
