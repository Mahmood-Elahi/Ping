package ping

import (
	"net/url"
	"strings"
)

func exalead(s *scan) error {
	t := s.Target
	if t.EndpointVariant != "exalead_career_cards_v1" || strings.TrimSuffix(t.EndpointURL, "/") != "https://"+host(t.EndpointURL)+"/apisearch/card_search_api" || t.MaxPages > 2 || t.MaxJobs > 20 || t.PageSize > 15 || len(t.AllowedApplyHosts) == 0 {
		return errIdentity
	}
	return s.counted(t.PageSize, func(off int) ([]any, int, error) {
		m, e := s.fetch(t.EndpointURL, Object{"q": `#all card_content_lang:en   (card_content_type="career") `, "s": "desc(card_content_start_datetime)", "b": off, "hf": t.PageSize, "output_format": "json"})
		if e != nil {
			return nil, 0, e
		}
		n := integer(m["nhits"])
		rows := array(m["hits"])
		if n == 0 && len(rows) > 0 || off == 0 && n != 0 && len(rows) == 0 {
			return nil, 0, errSchema
		}
		return rows, n, nil
	}, func(item Object) (Job, error) {
		meta := map[string]string{}
		for _, v := range array(item["metas"]) {
			if obj(v) == nil {
				return Job{}, errRecord
			}
			k, val := field(v, "name"), field(v, "value")
			if val == "" {
				continue
			}
			if prev := meta[k]; prev != "" && prev != val && contains(k, "card_id", "content_title", "content_cta_1_url", "content_cta_1_url_id", "content_info_2_value", "content_type_display_text", "content_start_datetime", "content_summary", "content_cta_2_url") {
				return Job{}, errRecord
			}
			meta[k] = val
		}
		id := meta["card_id"]
		link := first(meta["content_cta_1_url"], meta["content_cta_1_url_id"])
		u, e := url.Parse(link)
		if e != nil || id == "" || !t.apply(link) || !strings.HasSuffix(strings.TrimRight(u.Path, "/"), "-"+id) {
			return Job{}, errIdentity
		}
		j := t.job("exalead:"+host(t.EndpointURL), "exalead:"+id, meta["content_title"], meta["content_info_2_value"], link)
		j.Offices = unique(j.Location)
		j.Departments = unique(meta["content_type_display_text"])
		j.Updated = meta["content_start_datetime"]
		j.Description = meta["content_summary"]
		j.Raw = Object{"platform": "exalead", "endpoint_variant": t.EndpointVariant, "external_job_id": id, "apply_url": meta["content_cta_2_url"]}
		return j, nil
	})
}
func ancestor(n *node, name string) *node {
	for ; n != nil; n = n.Parent {
		if n.Data == name {
			return n
		}
	}
	return nil
}
func jobvite(s *scan) error {
	t := s.Target
	const site = "https://jobs.jobvite.com/"
	if t.EndpointVariant != "server_search_total_v1" || !re(`^[a-z0-9][a-z0-9-]{0,99}$`).MatchString(t.Slug) || strings.TrimSuffix(t.ListingURL, "/") != site+t.Slug+"/search" || !t.apply(t.ListingURL) || t.MaxJobs > 500 || t.MaxPages != 1 || t.MaxResponseBytes > 4000000 {
		return errIdentity
	}
	r, e := s.detail(t.CareersURL)
	if e != nil {
		return e
	}
	doc := document(r.body)
	if !matches(t.IdentityRegex, clean(content(doc))) {
		return errIdentity
	}
	found := false
	for _, a := range selectAll(doc, "a[href]") {
		u, e := url.Parse(absolute(t.CareersURL, attr(a, "href")))
		if e == nil && allowed(u.String(), "jobs.jobvite.com") && strings.HasPrefix(fold(u.Path)+"/", "/"+t.Slug+"/") {
			found = true
			break
		}
	}
	if !found {
		return errIdentity
	}
	r, e = s.get(t.ListingURL, nil)
	if e != nil {
		return e
	}
	doc = document(r.body)
	ranges := selectAll(doc, ".jv-pagination-text")
	if len(ranges) != 1 {
		return errSchema
	}
	m := re(`(?i)^(?:displaying\s+)?(\d+)\s*(?:to|[-‐-―−])\s*(\d+)\s+of\s+(\d+)$`).FindStringSubmatch(visible(ranges[0]))
	if m == nil {
		return errSchema
	}
	start, end, n := number(m[1]), number(m[2]), number(m[3])
	links := selectAll(doc, "table.jv-job-list td.jv-job-list-name a")
	if n > t.MaxJobs {
		return errLimit
	}
	if n < 0 || end != n || start != 1 && !(n == 0 && start == 0) || len(links) != n {
		return errSchema
	}
	s.verified()
	src := "jobvite:" + t.Slug
	for _, a := range links {
		link := absolute(r.url, attr(a, "href"))
		id := capture("(?i)^https://jobs\\.jobvite\\.com/"+t.Slug+"/job/([^/?#]+)/?$", link)
		loc := text(ancestor(a, "tr"), "td.jv-job-list-location")
		if id == "" || loc == "" {
			return errRecord
		}
		j := t.job(src, src+":"+id, visible(a), loc, link)
		j.Offices = unique(loc)
		j.Raw = Object{"platform": "jobvite", "endpoint_variant": t.EndpointVariant, "external_job_id": id}
		if e = s.add(j); e != nil {
			return e
		}
	}
	return s.total(n)
}
func teamtailor(s *scan) error {
	t := s.Target
	next := t.ListingURL
	if t.EndpointVariant != "server_rendered_jobs_v1" || t.MaxPages > 2 || t.MaxJobs > 20 || !t.apply(next) {
		return errIdentity
	}
	src := "teamtailor:" + host(next)
	seen := map[string]bool{}
	for range t.MaxPages {
		if seen[next] {
			return errLoop
		}
		seen[next] = true
		r, e := s.get(next, nil)
		if e != nil {
			return e
		}
		doc := document(r.body)
		if rejectedPage(doc) || !matches(t.IdentityRegex, clean(content(doc))) {
			return errIdentity
		}
		cards := selectAll(doc, "ul#jobs_list_container > li")
		if len(cards) == 0 {
			return errSchema
		}
		s.verified()
		for _, card := range cards {
			if len(s.Jobs) >= t.MaxJobs {
				return errLimit
			}
			a := selectAll(card, `a[href*="/jobs/"]`)
			if len(a) != 1 {
				return errRecord
			}
			link := official(t, next, attr(a[0], "href"))
			u, e := url.Parse(link)
			if e != nil {
				return errIdentity
			}
			id := capture(`/jobs/([1-9][0-9]{0,19})(?:-|$)`, u.Path)
			var values []string
			for _, el := range selectAll(card, "span.text-base > span") {
				if v := visible(el); !contains(v, "", "·") && !contains("mx-[2px]", strings.Fields(attr(el, "class"))...) {
					values = append(values, v)
				}
			}
			if id == "" || len(values) < 2 {
				return errRecord
			}
			j := t.job(src, src+":"+id, visible(a[0]), strings.Join(values[1:], " | "), link)
			j.Departments = values[:1]
			j.Offices = values[1:]
			j.Raw = Object{"platform": "teamtailor", "endpoint_variant": t.EndpointVariant, "external_job_id": id}
			if e = s.add(j); e != nil {
				return e
			}
		}
		links := selectAll(doc, "a[rel=next][href]")
		if len(links) == 0 {
			s.end("terminal_page")
			return nil
		}
		next = absolute(next, attr(links[0], "href"))
		if len(links) != 1 || !allowed(next, host(t.ListingURL)) {
			return errIdentity
		}
		if len(s.Jobs) >= t.MaxJobs {
			return errLimit
		}
	}
	return errLimit
}
