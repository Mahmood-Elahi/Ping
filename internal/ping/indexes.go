package ping

import (
	"net/url"
	"strings"
)

func aurora(s *scan) error {
	t := s.Target
	if t.EndpointURL != "https://"+host(t.CareersURL)+"/api/jobs-index" {
		return errIdentity
	}
	m, e := s.fetch(t.EndpointURL, nil)
	if e != nil {
		return e
	}
	var index Object
	rows := array(m["jobs"])
	if rows == nil || !decode(field(m, "index"), &index) {
		return errSchema
	}
	n := integer(index["documentCount"])
	ids := obj(index["documentIds"])
	if ids == nil || n != len(rows) || n != len(ids) || n != integer(index["nextId"]) {
		return errConflict
	}
	if n > t.MaxJobs {
		return errLimit
	}
	indexed := map[string]bool{}
	for _, v := range ids {
		indexed[str(v)] = true
	}
	src := "public_json:" + host(t.EndpointURL)
	for _, v := range rows {
		id, link := field(v, "id"), field(v, "applyLink")
		if !indexed[id] || !matches(rfc4122ID, id) || link != t.CareersURL+"?ashby_jid="+id || !t.apply(link) || array(at(v, "locations")) == nil {
			return errIdentity
		}
		delete(indexed, id)
		locs := labels(at(v, "locations"), "")
		j := t.job(src, src+":"+id, field(v, "title"), strings.Join(locs, ", "), link)
		j.Offices = locs
		j.Departments = unique(field(v, "category"))
		j.Updated = field(v, "updatedAt", "publishedDate")
		j.Raw = Object{"platform": "public_json", "external_job_id": id, "ats_job_id": field(v, "jobId"), "source_posted_at": at(v, "publishedDate"), "employment_type": field(v, "employmentType"), "is_remote": at(v, "isRemote") == true}
		if e = s.add(j); e != nil {
			return e
		}
	}
	if t.Name == "Aurora Innovation" && t.CareersURL == "https://aurora.tech/careers" && t.SourceScope == "default" && len(t.AllowedApplyHosts) == 1 {
		s.verified()
	}
	return s.total(n)
}
func wordpress(s *scan) error {
	t := s.Target
	if t.EndpointURL != "https://"+host(t.CareersURL)+"/wp-json/wp/v2/roles" {
		return errIdentity
	}
	deliveroo := t.Name == "Deliveroo" && t.CareersURL == "https://careers.deliveroo.co.uk/" && t.SourceScope == "default" && sameSet(t.AllowedApplyHosts, []string{"careers.deliveroo.co.uk"})
	size := min(100, t.PageSize)
	src := "public_json:" + host(t.EndpointURL)
	e := s.counted(size, func(offset int) ([]any, int, error) {
		page := 1 + offset/size
		r, e := s.get(t.EndpointURL, Object{"_adjust_ids": "true", "locations_slug": "", "teams_slug": "", "order": "asc", "orderby": "title", "per_page": size, "page": page})
		if e != nil {
			return nil, 0, e
		}
		var rows []any
		if !decode(r.body, &rows) {
			return nil, 0, errSchema
		}
		n, pages := number(r.header.Get("X-WP-Total")), number(r.header.Get("X-WP-TotalPages"))
		if deliveroo && n == 0 || n < 0 || pages != max(1, (n+size-1)/size) {
			return nil, 0, errSchema
		}
		if pages > t.MaxPages {
			return nil, 0, errLimit
		}
		return rows, n, nil
	}, func(m Object) (Job, error) {
		meta := obj(m["meta"])
		id, link := field(m, "id"), field(m, "link")
		if integer(m["id"]) < 1 || !t.apply(link) || meta == nil {
			return Job{}, errIdentity
		}
		if deliveroo {
			u, _ := url.Parse(link)
			if m["status"] != "publish" || m["type"] != "role" || len(array(at(m, "_links.self"))) != 1 || field(m, "_links.self.0.href") != t.EndpointURL+"/"+id || !matches(`^/role/[a-z0-9%-]+/$`, u.Path) || u.RawQuery != "" || u.Fragment != "" {
				return Job{}, errIdentity
			}
		}
		j := t.job(src, src+":"+id, clean(htmlText(field(m, "title.rendered"))), field(meta, "ats_location", "ashby_location", "greenhouse_location"), link)
		j.Offices = unique(j.Location)
		j.Updated = field(m, "modified_gmt", "modified")
		j.Raw = Object{"platform": "public_json", "external_job_id": id, "ats_req_id": field(meta, "ats_req_id", "ashby_req_id"), "ats_platform": field(meta, "ats_platform"), "is_remote": meta["ats_remote"] == true || meta["ashby_remote"] == true || meta["greenhouse_remote"] == true}
		return j, nil
	})
	if !deliveroo {
		s.Identity = "unproven"
	}
	return e
}
