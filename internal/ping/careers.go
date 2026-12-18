package ping

import (
	"net/url"
	"strings"
	"time"
)

func atlassian(s *scan) error {
	t := s.Target
	if t.Name != "Atlassian" {
		return errIdentity
	}
	r, e := s.request("GET", "https://www.atlassian.com/endpoint/careers/listings", nil, map[string]string{"User-Agent": "Mozilla/5.0", "Accept": "application/json"}, true)
	if e != nil {
		return e
	}
	var rows []Object
	if !decode(r.body, &rows) || len(rows) == 0 {
		return errSchema
	}
	seen := map[string]string{}
	for _, m := range rows {
		id, title, portal := field(m, "id"), field(m, "title"), field(m, "portalJobPost.portalUrl")
		link := first(field(m, "applyUrl"), portal)
		u, e := url.Parse(link)
		if e != nil || !HTTPS(link) || id == "" || title == "" || u.Fragment != "" || capture(`^/jobs/([^/]+)(?:/|$)`, u.Path) != id {
			return errIdentity
		}
		switch u.Host {
		case "careers-americas.icims.com", "careers-apac-atlassian.icims.com":
		case "globalcareers-atlassian.icims.com", "globalmobility-careers-atlassian.icims.com":
			if u.RawQuery != "mode=apply" || portal != strings.TrimSuffix(link, "?mode=apply") {
				return errIdentity
			}
			fallthrough
		case "careers-australia-atlassian.icims.com", "campus-globalcareers-atlassian.icims.com", "campus-americas.icims.com":
			slug := capture(`^/jobs/[0-9]+/([^/\\]+)/job/?$`, u.Path)
			if contains(slug, "", ".", "..") || !contains(u.RawQuery, "", "mode=apply", "mode=job") {
				return errIdentity
			}
		default:
			return errIdentity
		}
		fingerprint := u.Host + fold(strings.TrimSuffix(u.Path, "/")) + "?" + u.Query().Encode()
		if old, ok := seen[id]; ok {
			if old != fingerprint {
				return errRecord
			}
			continue
		}
		seen[id] = fingerprint
		locations := labels(m["locations"], "")
		j := t.job("custom:atlassian", id, title, strings.Join(locations, ", "), link)
		j.Offices = locations
		j.Departments = unique(field(m, "category"))
		j.Updated = field(m, "portalJobPost.updatedDate")
		var sections []string
		for _, k := range []string{"overview", "responsibilities", "qualifications"} {
			if v := field(m, k); v != "" {
				sections = append(sections, htmlText(v))
			}
		}
		j.Description = strings.TrimSpace(strings.Join(sections, "\n\n"))
		if e = s.add(j); e != nil {
			return e
		}
	}
	s.Accounted = ptr(len(rows))
	s.verified()
	s.atomic()
	return nil
}
func uber(s *scan) error {
	t := s.Target
	if t.Name != "Uber" {
		return errIdentity
	}
	return s.counted(10, func(offset int) ([]any, int, error) {
		page := 1 + offset/10
		if page > 1 {
			if e := s.wait(s.ctx, 100*time.Millisecond); e != nil {
				return nil, 0, e
			}
		}
		r, e := s.get("https://jobs.uber.com/api/jobs/search/", Object{"page": page, "pagesize": 10})
		if e != nil {
			return nil, 0, e
		}
		m, e := r.object()
		if e != nil || !hasType(r, "json") {
			return nil, 0, errSchema
		}
		n, rows := integer(m["totalJobs"]), array(m["jobs"])
		if n < 0 || integer(m["totalPages"]) != (n+9)/10 || integer(m["page"]) != page || integer(m["pageSize"]) != 10 || len(rows) != min(10, n-offset) {
			return nil, 0, errSchema
		}
		return rows, n, nil
	}, func(m Object) (Job, error) {
		id := field(m, "Id")
		link := ""
		for _, v := range array(m["Urls"]) {
			if at(v, "IsDefault") == true {
				if link != "" {
					return Job{}, errIdentity
				}
				link = field(v, "Url")
				if link == "" {
					return Job{}, errIdentity
				}
			}
		}
		if !matches(`^\d+$`, id) || field(m, "Reference") != id || link != "/en/jobs/"+id+"/" {
			return Job{}, errIdentity
		}
		if array(m["Locations"]) == nil || array(m["Teams"]) == nil {
			return Job{}, errSchema
		}
		for _, x := range array(m["Locations"]) {
			if obj(x) == nil {
				return Job{}, errRecord
			}
		}
		for _, x := range array(m["Teams"]) {
			if _, ok := x.(string); !ok {
				return Job{}, errRecord
			}
		}
		locs := labels(m["Locations"], "Address")
		j := t.job("custom:uber", id, clean(field(m, "Title")), strings.Join(locs, " | "), "https://jobs.uber.com"+link)
		j.Offices = locs
		j.Departments = labels(m["Teams"], "")
		j.Updated = field(m, "DisplayDate")
		j.Raw = Object{"platform": "uber", "endpoint_variant": "same_origin_search_api_v1", "external_job_id": id}
		return j, nil
	})
}
