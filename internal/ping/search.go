package ping

import (
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Keyword search may exhaust all configured terms without enumerating the
// employer. Never infer scope ownership from these search result counts.
type queryPage struct {
	jobs  []Job
	total *int
	more  *bool
}

func (s *scan) searches(defaults []string, fetch func(string, int) (queryPage, error)) error {
	t := s.Target
	s.ScopeUnproven = true
	terms := t.SearchTerms
	if len(terms) == 0 {
		terms = defaults
	}
	family := t.Family()
	seen := map[string]Job{}
	raw := 0
	for _, term := range terms {
		var total *int
		termSeen := map[string]int{}
		limit, maxJobs := t.MaxPages, t.MaxJobs
		if family == "google" {
			limit, maxJobs = 1000, 20000
		}
		if family == "ibm_search" {
			maxJobs = 20000
		}
		for page := 1; ; page++ {
			if page > limit || raw >= maxJobs {
				if family == "meta" {
					return errConflict
				}
				return errLimit
			}
			p, e := fetch(term, page)
			if e != nil {
				return e
			}
			if total != nil && (p.total == nil || *p.total != *total) {
				return errSchema
			}
			total = p.total
			if family == "ibm_search" {
				if total != nil && *total <= 100*(t.MaxPages+10) {
					limit = t.MaxPages + 10
				}
				limit = min(limit, t.MaxPages*len(terms)+10-s.PagesRequested+page)
			} else if total != nil && *total <= 20000 || family == "meta" && p.more != nil {
				limit, maxJobs = 1000, 20000
			}
			end := len(termSeen) + len(p.jobs)
			if total != nil && (*total < end || *total != end && (len(p.jobs) == 0 || no(p.more)) || *total == end && yes(p.more)) {
				return errSchema
			}
			for _, j := range p.jobs {
				if raw >= maxJobs {
					return errLimit
				}
				raw++
				if prev := termSeen[j.ID]; prev != 0 {
					if family != "amazon" || prev != page {
						return errSchema
					}
					s.Repeated = true
				}
				termSeen[j.ID] = page
				if old, ok := seen[j.ID]; ok {
					if family == "amazon" {
						if old.Title != j.Title || old.Location != j.Location || old.URL != j.URL || old.Updated != j.Updated {
							return errRecord
						}
					} else if compact(old) != compact(j) {
						return errRecord
					}
					continue
				}
				seen[j.ID] = j
				if e = s.add(j); e != nil {
					return e
				}
			}
			if family == "ibm_search" && total == nil {
				return errUnproven
			}
			if s.Repeated {
				return errLoop
			}
			if len(p.jobs) == 0 && yes(p.more) {
				return errConflict
			}
			if len(p.jobs) == 0 || no(p.more) || total != nil && end == *total || family == "amazon" && len(p.jobs) < 100 {
				if total != nil && end != *total || yes(p.more) {
					return errConflict
				}
				break
			}
		}
	}
	s.end("search_terms_exhausted")
	return nil
}

func querySignals(m Object) (queryPage, error) {
	p := queryPage{}
	for _, key := range []string{"", "pageInfo", "page_info", "pagination"} {
		part := m
		if key != "" {
			part = obj(m[key])
		}
		for _, k := range []string{"total", "hits", "total_count", "totalCount", "totalResults"} {
			if v, ok := part[k]; ok {
				n := integer(v)
				if n < 0 || p.total != nil && *p.total != n {
					return p, errSchema
				}
				p.total = &n
			}
		}
		for _, k := range []string{"hasMore", "has_more", "hasNextPage", "has_next_page", "hasNext", "has_next"} {
			if v, ok := part[k]; ok {
				b, ok := v.(bool)
				if !ok || p.more != nil && *p.more != b {
					return p, errSchema
				}
				p.more = &b
			}
		}
		for _, k := range []string{"next", "next_page", "nextPage", "nextCursor", "next_cursor", "next_url", "nextUrl"} {
			if v, ok := part[k]; ok {
				b := v != nil && v != "" && v != false
				if p.more != nil && *p.more != b {
					return p, errConflict
				}
				p.more = &b
			}
		}
	}
	return p, nil
}
func amazon(s *scan) error {
	if s.Target.Name != "Amazon" {
		return errIdentity
	}
	return s.searches([]string{"Principal Engineer", "Senior Principal Engineer", "Principal Software Engineer", "Senior SDE", "Principal SDE"}, func(term string, page int) (queryPage, error) {
		m, e := s.jsonGet("https://www.amazon.jobs/en/search.json", Object{"base_query": term, "result_limit": 100, "offset": 100 * (page - 1), "sort": "recent"}, map[string]string{"Accept": "application/json", "User-Agent": "Mozilla/5.0"}, true)
		if e != nil {
			return queryPage{}, e
		}
		p, e := querySignals(m)
		if e != nil {
			return p, e
		}
		rows := array(m["jobs"])
		if rows == nil || len(rows) > 100 {
			return p, errSchema
		}
		for _, x := range rows {
			path := field(x, "job_path")
			if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
				return p, errIdentity
			}
			j := s.Target.job("custom:amazon", field(x, "id", "id_icims"), field(x, "title"), field(x, "normalized_location", "location"), "https://www.amazon.jobs"+path)
			j.Updated = field(x, "posted_date", "updated_time")
			j.Offices = unique(j.Location)
			j.Departments = unique(field(x, "business_category"))
			j.Description = field(x, "description")
			p.jobs = append(p.jobs, j)
		}
		return p, nil
	})
}
func google(s *scan) error {
	if s.Target.Name != "Google" {
		return errIdentity
	}
	const base = "https://www.google.com/about/careers/applications/jobs/results/"
	return s.searches([]string{"Principal Engineer", "Staff Software Engineer", "Senior Staff"}, func(term string, page int) (queryPage, error) {
		p := queryPage{}
		r, e := s.request("GET", query(base, Object{"q": term, "page": page}), nil, map[string]string{"User-Agent": "Mozilla/5.0", "Accept": "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"}, true)
		if e != nil {
			return p, e
		}
		_, data, found := strings.Cut(r.body, "AF_initDataCallback({key: 'ds:1'")
		_, data, ok := strings.Cut(data, "data:")
		var payload []any
		decoder := json.NewDecoder(strings.NewReader(data))
		decoder.UseNumber()
		if !found || !ok || decoder.Decode(&payload) != nil || len(payload) == 0 || array(payload[0]) == nil {
			return p, errSchema
		}
		for _, x := range array(payload[0]) {
			link := field(x, "2")
			if len(array(x)) < 10 || !strings.HasPrefix(link, base) && !strings.HasPrefix(link, "https://www.google.com/about/careers/jobs/") {
				return p, errIdentity
			}
			locs := labels(at(x, "9"), "0")
			j := s.Target.job("custom:google", field(x, "0"), field(x, "1"), strings.Join(locs, ", "), link)
			j.Offices = locs
			j.Departments = unique(field(x, "7"))
			j.Description = htmlText(field(x, "10.1", "3.1"))
			if ts, e := strconv.ParseInt(field(x, "14.0", "13.0"), 10, 64); e == nil {
				j.Updated = time.Unix(ts, 0).UTC().Format("2006-01-02T15:04:05-07:00")
			}
			p.jobs = append(p.jobs, j)
		}
		return p, nil
	})
}
func ibmSearch(s *scan) error {
	return s.searches([]string{"hashicorp"}, func(term string, page int) (queryPage, error) {
		p := queryPage{}
		offset := (page - 1) * 100
		simple := Object{"query": term, "fields": strings.Fields("keywords^1 body^1 url^2 description^2 h1s_content^2 title^3 field_text_01")}
		body := Object{"appId": "careers", "scopes": []string{"careers2"}, "query": Object{"bool": Object{"must": []Object{{"simple_query_string": simple}}}}, "from": offset, "size": 100, "sort": []Object{{"_score": "desc"}, {"pageviews": "desc"}}, "lang": "zz", "localeSelector": Object{}, "sm": Object{"query": term, "lang": "zz"}, "_source": strings.Fields("_id title url description language entitled field_keyword_17 field_keyword_08 field_keyword_18 field_keyword_19")}
		r, e := s.request("POST", "https://www-api.ibm.com/search/api/v2", body, map[string]string{"User-Agent": "Mozilla/5.0", "Accept": "application/json", "Referer": "https://www.ibm.com/"}, true)
		if e != nil {
			return p, e
		}
		m, e := r.object()
		rows := array(at(m, "hits.hits"))
		if e != nil || rows == nil || len(rows) > 100 {
			return p, errSchema
		}
		if v := at(m, "hits.total"); v != nil {
			if obj(v) == nil || field(v, "relation") == "eq" {
				if obj(v) != nil {
					v = at(v, "value")
				}
				n := integer(v)
				if n < 0 || len(rows) != min(100, n-offset) {
					return p, errSchema
				}
				p.total = &n
			}
		}
		for _, hit := range rows {
			x := obj(at(hit, "_source"))
			link := field(x, "url")
			u, e := url.Parse(link)
			if e != nil || !s.Target.apply(link, "careers.ibm.com") || u.Host != "careers.ibm.com" || u.Path != "/careers/JobDetail" || u.Fragment != "" || len(u.Query()["jobId"]) != 1 || !matches(`^\d+$`, u.Query().Get("jobId")) {
				return p, errIdentity
			}
			j := s.Target.job("custom:ibm_search", u.Query().Get("jobId"), field(x, "title"), field(x, "field_keyword_19"), link)
			j.Offices = unique(j.Location)
			j.Departments = unique(field(x, "field_keyword_08"))
			j.Description = field(x, "description")
			p.jobs = append(p.jobs, j)
		}
		return p, nil
	})
}
