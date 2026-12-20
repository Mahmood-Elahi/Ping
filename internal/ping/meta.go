package ping

import (
	"net/url"
	"strings"
	"time"
)

func meta(s *scan) error {
	if s.Target.Name != "Meta" || s.Target.MaxJobs > 20 || s.Target.MaxPages > 3 {
		return errIdentity
	}
	const origin = "https://www.metacareers.com"
	const home = origin + "/jobsearch"
	const name = "CareersJobSearchResultsDataQuery"
	const agent = "job-radar/1.0 (read-only public careers scan)"
	var last time.Time
	fetch := func(method, link string, data any, h map[string]string) (response, error) {
		for attempt := 0; ; attempt++ {
			if pause := 500*time.Millisecond - s.clock().Sub(last); pause > 0 {
				if e := s.wait(s.ctx, pause); e != nil {
					return response{}, e
				}
			}
			r, e := s.request(method, link, data, h, method == "POST")
			last = s.clock()
			if e == nil && method == "POST" {
				if matches(`access denied|captcha|challenge-platform|cloudflare challenge|request blocked|verify you are human`, r.body) {
					return r, errBlocked
				}
				if strings.TrimSpace(r.body) == "" || matches(`bad gateway|gateway timeout|proxy error|service unavailable|temporarily unavailable|upstream connect error|upstream request timeout`, r.body) {
					e = errTransient
				}
			}
			if e != errTransient || attempt >= 2 {
				return r, e
			}
			backoff := time.Second << attempt
			if at := retryAt(r.header.Get("Retry-After"), last); at != nil {
				backoff = min(5*time.Second, at.Sub(last))
			}
			if e = s.wait(s.ctx, backoff); e != nil {
				return r, e
			}
		}
	}
	r, e := fetch("GET", home, nil, map[string]string{"User-Agent": agent, "Accept": "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"})
	if e != nil {
		return e
	}
	token := capture(`\["LSD",\[\],\{"token":"([^"]+)"`, r.body)
	if token == "" {
		return errSchema
	}
	rev := first(capture(`"client_revision":(\d+)`, r.body), "0")
	hsi := capture(`"hsi":"(\d+)"`, r.body)
	headers := map[string]string{"User-Agent": agent, "Accept": "*/*", "Origin": origin, "Referer": home, "X-FB-LSD": token, "X-FB-Friendly-Name": name}
	return s.searches([]string{"Principal Software Engineer", "Staff Software Engineer", "Production Engineer"}, func(term string, page int) (queryPage, error) {
		input := Object{"q": term, "is_leadership": false, "is_remote_only": false, "sort_by_new": false, "page": page}
		for _, k := range strings.Fields("divisions offices roles leadership_levels saved_jobs saved_searches sub_teams teams") {
			input[k] = []string{}
		}
		data := url.Values{"av": {"0"}, "__user": {"0"}, "__a": {"1"}, "__req": {str(page)}, "__rev": {rev}, "__hsi": {hsi}, "__ccg": {"GOOD"}, "__comet_req": {"15"}, "lsd": {token}, "fb_api_caller_class": {"RelayModern"}, "fb_api_req_friendly_name": {name}, "variables": {compact(Object{"search_input": input})}, "server_timestamps": {"true"}, "doc_id": {"29615178951461218"}}
		r, e := fetch("POST", origin+"/api/graphql/", data, headers)
		if e != nil {
			return queryPage{}, e
		}
		r.body = strings.TrimPrefix(strings.TrimSpace(r.body), "for (;;);")
		m, e := r.object()
		results := obj(at(m, "data.job_search_with_featured_jobs"))
		rows := array(results["all_jobs"])
		if e != nil || m["errors"] != nil && compact(m["errors"]) != "[]" || rows == nil {
			return queryPage{}, errSchema
		}
		p, e := querySignals(results)
		if e != nil {
			return p, e
		}
		for _, row := range rows {
			id := field(row, "id")
			if !matches(`^[a-z0-9_-]+$`, id) {
				return p, errRecord
			}
			locs := labels(at(row, "locations"), "")
			j := s.Target.job("custom:meta", id, field(row, "title"), strings.Join(locs, ", "), origin+"/jobs/"+id+"/")
			j.Offices = locs
			j.Departments = labels(at(row, "teams"), "")
			var parts []string
			if len(j.Departments) > 0 {
				parts = append(parts, "Teams: "+strings.Join(j.Departments, ", "))
			}
			if sub := labels(at(row, "sub_teams"), ""); len(sub) > 0 {
				parts = append(parts, "Sub-teams: "+strings.Join(sub, ", "))
			}
			j.Description = strings.Join(parts, "; ")
			p.jobs = append(p.jobs, j)
		}
		return p, nil
	})
}
