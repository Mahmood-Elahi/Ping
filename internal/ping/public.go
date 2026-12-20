package ping

import (
	"encoding/json"
	"net/url"
	"strings"
)

// Public JSON contracts bind the feed to an exact recruiting site. Several
// require a script published by that site to name the configured endpoint.
func publicJSON(s *scan) error {
	t := s.Target
	variant := t.EndpointVariant
	base := strings.TrimRight(t.CareersURL, "/")
	api := t.EndpointURL
	if !HTTPS(base) || !HTTPS(api) || len(t.AllowedApplyHosts) == 0 {
		return errIdentity
	}
	if variant == "wordpress_roles_v1" || variant == "aurora_jobs_index_v1" {
		if host(api) != host(base) {
			return errIdentity
		}
		if variant == "wordpress_roles_v1" {
			return wordpress(s)
		}
		return aurora(s)
	}
	if !sameSet(t.AllowedSourceHosts, []string{host(api)}) || !sameSet(t.AllowedApplyHosts, []string{host(base)}) {
		return errIdentity
	}
	binding, pattern := "", ""
	switch variant {
	case "optiver_jobs_v1":
		if host(base) != "www.optiver.com" || api != "https://www.optiver.com/en/api/v1/jobs" || t.PageSize != 16 {
			return errIdentity
		}
	case "unitree_jobs_v1":
		if base != "https://www.unitree.com/position" || api != "https://api.unitree.com/website/job/list?perPage=50" {
			return errIdentity
		}
	case "valve_jobs_v1":
		if base != "https://www.valvesoftware.com/en" || api != "https://www.valvesoftware.com/en/jobs/job-search?search=" {
			return errIdentity
		}
		pattern = `^/en/public/javascript/jobs\.js$`
		binding = api
	case "roblox_jobs_v1":
		if base != "https://careers.roblox.com/jobs" || api != "https://d32kbl9jppd7az.cloudfront.net/careers/jobs.json" || t.MaxJobs != 500 || t.MaxPages != 1 || t.MaxScripts > 20 || t.MaxScriptBytes > 1000000 {
			return errIdentity
		}
		pattern = `^/_next/static/chunks/[^/?#]+\.js$`
		binding = api
	case "dyson_jobs_v1":
		if base != "https://careers.dyson.com/en-gb/search-results" || api != "https://careers.dyson.com/en-gb/api/search/jobs/" || t.PageSize != 10 || t.MaxPages > 50 || t.MaxJobs > 500 || t.MaxScripts > 5 || t.MaxScriptBytes > 1000000 {
			return errIdentity
		}
		pattern = `^/js/search-[a-zA-Z0-9]+\.min\.js$`
		binding = "/api/search/jobs/"
	case "shazamme_job_results_v1":
		if t.SiteID != "a5bcebfa-981b-46cd-b46f-ad91a50505b8" || api != "https://shazamme.io/job-results/"+t.SiteID || host(base) != "www.careers.zoom.us" || t.ApplyURLTemplate != "https://www.careers.zoom.us{path}" || t.JobAttributionRegex == "" {
			return errIdentity
		}
	default:
		return errIdentity
	}
	r, e := s.detail(t.CareersURL)
	if e != nil {
		return e
	}
	doc := document(r.body)
	switch variant {
	case "unitree_jobs_v1":
		if !strings.Contains(r.body, "Unitree Robotics") || !strings.Contains(r.body, `apiBase:"https://api.unitree.com/website"`) {
			return errIdentity
		}
	case "valve_jobs_v1":
		if !strings.Contains(r.body, "Valve Corporation") {
			return errIdentity
		}
	case "shazamme_job_results_v1":
		if !strings.Contains(r.body, t.SiteID) || !matches(t.IdentityRegex, r.body) {
			return errIdentity
		}
	default:
		if !matches(t.IdentityRegex, clean(content(doc))) {
			return errIdentity
		}
	}
	if pattern != "" {
		var links []string
		for _, elem := range selectAll(doc, "script[src]") {
			link := absolute(base+"/", attr(elem, "src"))
			u, e := url.Parse(link)
			if e == nil && allowed(link, host(base)) && re(pattern).MatchString(u.Path) && u.Fragment == "" && (variant != "roblox_jobs_v1" || u.RawQuery == "") {
				links = append(links, link)
			}
		}
		links = unique(links...)
		if len(links) == 0 || len(links) > t.MaxScripts || len(links) > 1 && variant != "roblox_jobs_v1" {
			return errIdentity
		}
		found := false
		for _, link := range links {
			js, e := s.detail(link)
			if e != nil {
				return e
			}
			if len(js.body) > t.MaxScriptBytes {
				return errLimit
			}
			if strings.Contains(js.body, binding) || variant == "roblox_jobs_v1" && strings.Contains(js.body, "d32kbl9jppd7az.cloudfront.net/careers") && strings.Contains(js.body, "/jobs.json") {
				found = true
				break
			}
		}
		if !found {
			return errIdentity
		}
	}
	s.verified()
	switch variant {
	case "optiver_jobs_v1":
		if !strings.Contains(strings.ReplaceAll(r.body, `\/`, "/"), "/en/api/v1/jobs") {
			return errIdentity
		}
		return s.counted(16, func(offset int) ([]any, int, error) {
			if offset/16 >= t.MaxPages {
				return nil, 0, errLimit
			}
			m, e := s.fetch(api, Object{"from": offset, "size": 16})
			if e != nil {
				return nil, 0, e
			}
			n := integer(m["totalCount"])
			rows := array(m["items"])
			if n > t.MaxJobs {
				return nil, 0, errLimit
			}
			if len(rows) != min(16, n-offset) {
				return nil, 0, errSchema
			}
			return rows, n, nil
		}, t.publicJob)
	case "dyson_jobs_v1":
		return s.counted(10, func(off int) ([]any, int, error) {
			page := off/10 + 1
			m, e := s.fetch(api, Object{"q": "", "pagesize": 10, "page": page, "minpage": page, "maxpage": page, "sort": "Score", "earlycareers": 0})
			if e != nil {
				return nil, 0, e
			}
			rows, n := array(m["items"]), integer(m["totalItems"])
			if n > min(t.MaxJobs, t.MaxPages*10) {
				return nil, 0, errLimit
			}
			for _, k := range []string{"page", "minPage", "maxPage"} {
				if integer(at(m, "originalQuery."+k)) != page {
					return nil, 0, errConflict
				}
			}
			if m["success"] != true || len(rows) != min(10, n-off) || m["isFirst"] != (page == 1) || m["isLast"] != (off+len(rows) == n) {
				return nil, 0, errSchema
			}
			return rows, n, nil
		}, t.publicJob)
	}
	r, e = s.get(api, nil)
	if e != nil {
		return e
	}
	var rows []Object
	switch variant {
	case "valve_jobs_v1":
		// The keyed object preserves provider order in exported job lists.
		d := json.NewDecoder(strings.NewReader(r.body))
		d.UseNumber()
		if tok, e := d.Token(); e != nil || tok != json.Delim('{') {
			return errSchema
		}
		for d.More() {
			key, e := d.Token()
			var row Object
			if e != nil || d.Decode(&row) != nil || field(row, "reqid") != key {
				return errIdentity
			}
			rows = append(rows, row)
		}
		if _, e = d.Token(); e != nil || !json.Valid([]byte(r.body)) {
			return errSchema
		}
	case "unitree_jobs_v1":
		m, e := r.object()
		items := array(at(m, "data.items"))
		if e != nil || integer(m["code"]) != 100 || items == nil || len(items) > 50 || integer(at(m, "data.count")) != len(items) {
			return errSchema
		}
		for _, x := range items {
			rows = append(rows, obj(x))
		}
	case "roblox_jobs_v1", "shazamme_job_results_v1":
		if !decode(r.body, &rows) || rows == nil {
			return errSchema
		}
		if variant == "roblox_jobs_v1" && len(rows) > 500 {
			return errLimit
		}
		if variant == "shazamme_job_results_v1" {
			for _, k := range strings.Fields("content-range link x-has-more x-limit x-next-page x-offset x-page x-page-count x-per-page x-total-pages") {
				if r.header.Get(k) != "" {
					return errConflict
				}
			}
			for _, k := range []string{"X-Total-Count", "X-Total"} {
				if v := r.header.Get(k); v != "" {
					if number(v) != len(rows) {
						return errConflict
					}
					if e = s.total(len(rows)); e != nil {
						return e
					}
				}
			}
		}
	}
	for _, m := range rows {
		job, e := t.publicJob(m)
		if e != nil {
			return e
		}
		if e = s.add(job); e != nil {
			return e
		}
	}
	s.atomic()
	return nil
}

func (t Target) publicJob(m Object) (Job, error) {
	variant := t.EndpointVariant
	src := "public_json:" + host(t.EndpointURL)
	id := field(m, "id")
	j := t.job(src+":"+variant, "", clean(field(m, "title")), "", "")
	j.Raw = Object{"platform": "public_json", "endpoint_variant": variant}
	switch variant {
	case "optiver_jobs_v1":
		id = field(m, "componentID")
		j.URL = absolute(t.CareersURL, field(m, "href"))
		u, e := url.Parse(j.URL)
		if e != nil || integer(m["componentID"]) <= 0 || !matches(`^/join-us/jobs/[a-z0-9][a-z0-9/_-]*/?$`, u.Path) || strings.Contains(u.Path, "//") || u.RawQuery != "" || u.Fragment != "" {
			return Job{}, errIdentity
		}
		j.Location = clean(field(m, "location"))
		j.Departments = unique(field(m, "domain"))
	case "unitree_jobs_v1":
		if !matches(`^\d+$`, id) {
			return Job{}, errRecord
		}
		j.Source = src + ":website-job-list"
		j.URL = "https://www.unitree.com/position/" + id
		j.Updated = field(m, "postTime")
		j.Departments = unique(field(m, "categoryId"))
		j.Raw["city_id"] = field(m, "cityId")
		j.Raw["group_id"] = field(m, "groupId")
	case "valve_jobs_v1":
		id = field(m, "reqid")
		if !matches(`^\d+$`, id) {
			return Job{}, errRecord
		}
		j.Source = src + ":job-search"
		j.Title = field(m, "name")
		j.URL = "https://www.valvesoftware.com/en/jobs?job_id=" + id
		j.Location = "Bellevue, Washington, United States"
		j.Description = clean(htmlText(field(m, "description")))
	case "roblox_jobs_v1":
		j.Location = clean(field(m, "location"))
		j.URL = "https://careers.roblox.com/jobs/" + id
		_, isBool := m["early_career"].(bool)
		kind, isString := m["employment_type"].(string)
		if !isBool || !isString || integer(m["id"]) < 1 || j.Location == "" {
			return Job{}, errRecord
		}
		j.Raw["early_career"] = m["early_career"]
		j.Raw["employment_type"] = strings.TrimSpace(kind)
		for _, k := range []string{"department", "groups"} {
			a := array(m[k])
			if a == nil {
				return Job{}, errRecord
			}
			for _, v := range a {
				label, ok := v.(string)
				if !ok || clean(label) == "" {
					return Job{}, errRecord
				}
				j.Departments = append(j.Departments, label)
			}
		}
		j.Departments = unique(j.Departments...)
	case "dyson_jobs_v1":
		j.Location = clean(field(m, "locationsText"))
		j.URL = strings.Replace(field(m, "url"), "http://", "https://", 1)
		if j.Location == "" || capture(`^https://careers\.dyson\.com/en-gb/job-description/[^/]+/(JR[0-9]+)/?$`, j.URL) != id || id == "" {
			return Job{}, errIdentity
		}
		j.Departments = unique(field(m, "teamsText"))
		j.Description = clean(field(m, "description"))
		j.Updated = field(m, "postedDateIso", "postedDate")
		j.Raw["source_posted_at"] = null(j.Updated)
	case "shazamme_job_results_v1":
		v := obj(m["data"])
		if len(m) != 1 || v == nil {
			return Job{}, errSchema
		}
		for key := range v {
			if contains(fold(key), "count", "cursor", "hasmore", "limit", "next", "nextcursor", "nextpage", "offset", "page", "pagecount", "pagesize", "total", "totalcount", "totalpages") {
				return Job{}, errConflict
			}
		}
		id = field(v, "jobID")
		ref := field(v, "referenceNumber")
		u, e := url.Parse(field(v, "jobURL"))
		if e != nil || u.Scheme != "https" || u.Host != "careers.zoom.com" || u.User != nil || !matches(`^/job-details/[a-z0-9-]+-jobs-[0-9]+$`, u.Path) || u.RawQuery != "" || u.Fragment != "" || !matches(rfc4122ID, id) || ref == "" || v["activeStatus"] != true || fold(field(v, "siteID")) != fold(t.SiteID) {
			return Job{}, errIdentity
		}
		advertiser := field(v, "advertiserName")
		site := field(v, "siteName")
		if fold(advertiser) != "zoom" || fold(site) != "zoom careers" || !matches("^(?:"+t.JobAttributionRegex+")$", advertiser) || !matches(t.IdentityRegex, site) {
			return Job{}, errIdentity
		}
		j.URL = strings.ReplaceAll(t.ApplyURLTemplate, "{path}", u.Path)
		j.Source = src + ":" + fold(t.SiteID)
		j.Title = clean(htmlText(field(v, "jobName")))
		j.Description = clean(htmlText(field(v, "fullDescription")))
		j.Offices = unique(field(v, "city"), field(v, "state"), field(v, "country"))
		j.Location = strings.Join(j.Offices, ", ")
		j.Departments = unique(field(v, "category"))
		j.Updated = field(v, "changedOnUTC", "postedDate")
		j.Raw["requisition_id"] = ref
		j.Raw["site_id"] = t.SiteID
		j.Raw["advertiser"] = advertiser
		j.Raw["source_posted_at"] = v["postedDate"]
	default:
		return Job{}, errSchema
	}
	if !t.apply(j.URL) || id == "" {
		return Job{}, errIdentity
	}
	if len(j.Offices) == 0 {
		j.Offices = unique(j.Location)
	}
	j.ID = src + ":" + id
	j.Raw["external_job_id"] = id
	return j, nil
}
