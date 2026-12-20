package ping

import (
	"net/url"
	"slices"
	"strings"
	"time"
)

func lever(s *scan) error {
	t := s.Target
	if !matches(`^[a-z0-9][a-z0-9_-]{0,99}$`, t.Slug) || !contains(t.EndpointVariant, "", "postings_api_v0", "postings_api_v0_official_link") || t.MaxPages > 25 || t.MaxJobs > 500 || t.MaxResponseBytes > 3000000 {
		return errIdentity
	}
	endpoint := strings.TrimSuffix(first(t.EndpointURL, "https://api.lever.co/v0/postings/"+t.Slug), "/")
	domain := "lever.co"
	if host(endpoint) == "api.eu.lever.co" {
		domain = "eu.lever.co"
	}
	if endpoint != "https://api."+domain+"/v0/postings/"+t.Slug {
		return errIdentity
	}
	board := "https://jobs." + domain + "/" + t.Slug
	if t.EndpointVariant == "postings_api_v0_official_link" {
		if !allowed(t.CareersURL, t.AllowedSourceHosts...) {
			return errIdentity
		}
		r, e := s.get(t.CareersURL, nil)
		if e != nil {
			return e
		}
		if !matches(t.IdentityRegex, htmlText(r.body)) || !strings.Contains(fold(r.body), fold(board)) {
			return errIdentity
		}
	}
	seen := map[string]bool{}
	for page, offset := 0, 0; page < t.MaxPages+10; page++ {
		limit := 20
		if t.MaxJobs > len(s.Jobs) {
			limit = min(limit, t.MaxJobs-len(s.Jobs))
		}
		p := Object{"mode": "json", "limit": limit}
		if offset > 0 {
			p["skip"] = offset
		}
		if len(t.DepartmentAllowlist) > 0 {
			p["department"] = t.DepartmentAllowlist
		}
		r, e := s.get(endpoint, p)
		if e != nil {
			return e
		}
		if ct := r.header.Get("Content-Type"); ct != "" && !strings.Contains(fold(ct), "json") {
			return errSchema
		}
		var rows []Object
		if !decode(r.body, &rows) || rows == nil {
			return errSchema
		}
		if len(rows) > limit {
			return errLimit
		}
		for _, m := range rows {
			id, link := field(m, "id"), strings.Split(field(m, "hostedUrl"), "#")[0]
			if !matches(`^[a-z0-9][a-z0-9_-]{0,199}$`, id) || seen[fold(id)] {
				return errLoop
			}
			seen[fold(id)] = true
			u, _ := url.Parse(link)
			if !t.apply(link, "jobs."+domain) || host(link) != "jobs."+domain || !strings.EqualFold(u.Path, "/"+t.Slug+"/"+id) {
				return errIdentity
			}
			if m["categories"] != nil && obj(m["categories"]) == nil {
				return errSchema
			}
			dep := field(m, "categories.department")
			if len(t.DepartmentAllowlist) > 0 && !slices.ContainsFunc(t.DepartmentAllowlist, func(d string) bool { return strings.EqualFold(d, dep) }) {
				s.ScopeUnproven = true
				continue
			}
			j := t.job("lever:"+t.Slug, id, field(m, "text"), field(m, "categories.location"), link)
			j.Departments = unique(dep, field(m, "categories.team"))
			j.Offices = unique(j.Location)
			j.Updated = field(m, "createdAt")
			j.Description = field(m, "descriptionPlain", "description")
			j.Raw = Object{"platform": "lever", "endpoint_variant": first(t.EndpointVariant, "postings_api_v0"), "external_job_id": id, "lever_department": dep}
			if e := s.add(j); e != nil {
				return e
			}
		}
		s.verified()
		offset += len(rows)
		// This exact offset API has a reviewed short-page contract. A full page always needs a probe.
		if len(rows) < limit {
			s.More = ptr(false)
			s.end("natural_terminal_page")
			s.Total = &offset
			return nil
		}
	}
	return errLimit
}

func smartRecruiters(s *scan) error {
	t := s.Target
	extended := t.Name == "Bosch" && t.Slug == "BoschGroup" && t.SourceScope == "default" && t.IdentityRegex == "^Bosch Group$" && t.CareersURL == "https://jobs.bosch.com/en/" && !t.SelectiveDetailEnrichment && t.PageSize == 100 && t.MaxPages == 65 && t.MaxJobs == 6500
	if !matches(`^[A-Za-z0-9][A-Za-z0-9_-]{1,99}$`, t.Slug) || t.EndpointURL != "https://api.smartrecruiters.com/v1/companies/"+t.Slug+"/postings" || t.EndpointVariant != "companies_postings_v1" || t.IdentityRegex == "" || t.PageSize > 100 || (!extended && (t.MaxJobs > 5000 || t.MaxPages > 50)) {
		return errIdentity
	}
	source := "smartrecruiters:" + fold(t.Slug)
	seen := map[string]bool{}
	var all []Object
	for page := 0; page < t.MaxPages; page++ {
		size := t.PageSize
		if size == 20 {
			size = 100
		}
		offset := page * size
		if page > 0 {
			if e := s.wait(s.ctx, 200*time.Millisecond); e != nil {
				return e
			}
		}
		m, e := s.fetch(t.EndpointURL, Object{"limit": size, "offset": offset})
		if e != nil {
			return e
		}
		rows := array(m["content"])
		n := integer(m["totalFound"])
		if rows == nil || len(rows) > size || integer(m["limit"]) != size || integer(m["offset"]) != offset {
			return errSchema
		}
		if e = s.total(n); e != nil {
			return e
		}
		if len(rows)+offset > n || len(rows) == 0 && n > offset {
			return errConflict
		}
		for _, x := range rows {
			id := field(x, "id")
			if !matches(`^\d{6,18}$`, id) || !strings.EqualFold(field(x, "ref"), t.EndpointURL+"/"+id) || !smartCompany(t, x) {
				return errIdentity
			}
			if seen[id] {
				return errMutation
			}
			seen[id] = true
			all = append(all, obj(x))
		}
		if len(all) == n {
			break
		}
		if len(all) >= t.MaxJobs {
			break
		}
		if len(rows) < size {
			return errConflict
		}
	}
	s.verified()
	for _, m := range all[:min(len(all), t.MaxJobs)] {
		id := field(m, "id")
		link := "https://jobs.smartrecruiters.com/" + t.Slug + "/" + id
		ref := field(m, "ref")
		loc := smartLocation(m)
		title := clean(field(m, "name"))
		if loc == "" || title == "" || !t.apply(link) {
			return errRecord
		}
		j := t.job(source, id, title, loc, link)
		hydrated := t.SelectiveDetailEnrichment && s.Total != nil && len(all) == *s.Total
		if hydrated {
			r, e := s.detail(ref)
			if e != nil {
				if e == errLimit {
					return e
				}
				s.unreadable(source, id, e)
				continue
			}
			d, e := r.object()
			if e != nil {
				return e
			}
			u, e := url.Parse(field(d, "applyUrl"))
			if e != nil || !t.apply(u.String()) || u.Fragment != "" || !(u.Path == "/"+t.Slug+"/"+id || strings.HasPrefix(u.Path, "/"+t.Slug+"/"+id+"-")) || field(d, "id") != id || !smartCompany(t, d) || smartLocation(d) != loc || clean(field(d, "name")) != title || first(field(d, "ref"), ref) != ref {
				return errIdentity
			}
			m = d
			j.URL = u.String()
			var parts []string
			for _, k := range []string{"companyDescription", "jobDescription", "qualifications", "additionalInformation"} {
				if v := htmlText(field(m, "jobAd.sections."+k+".text")); v != "" {
					parts = append(parts, v)
				}
			}
			j.Description = strings.Join(parts, "\n")
		}
		j.Updated = field(m, "releasedDate")
		j.Offices = unique(j.Location)
		j.Departments = unique(field(m, "department.label", "department"), field(m, "function.label", "function"))
		j.Raw = Object{"platform": "smartrecruiters", "endpoint_variant": t.EndpointVariant, "company_identifier": t.Slug, "company_name": clean(field(m, "company.name")), "detail_url": j.URL, "apply_url": j.URL, "api_detail_url": ref, "ref_number": field(m, "refNumber"), "source_posted_at": m["releasedDate"]}
		if !hydrated {
			j.Raw["hydration"] = "inventory_only"
		} else {
			for path, k := range map[string]string{"typeOfEmployment.label": "employment_type", "experienceLevel.label": "experience_level", "language.code": "language"} {
				if v := field(m, path); v != "" {
					j.Raw[k] = v
				}
			}
		}
		if e := s.hydrated(j); e != nil {
			return e
		}
	}
	if s.Total == nil || len(s.Inventory) != *s.Total {
		return errLimit
	}
	return nil
}
func smartCompany(t Target, m any) bool {
	return strings.EqualFold(field(m, "company.identifier"), t.Slug) && matches("^(?:"+t.IdentityRegex+")$", clean(field(m, "company.name")))
}
func smartLocation(m any) string {
	return first(field(m, "location.fullLocation"), strings.Join(unique(field(m, "location.city"), field(m, "location.region"), field(m, "location.country")), ", "))
}
