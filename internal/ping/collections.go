package ping

import (
	"slices"
	"strings"
)

const uuidPattern = `^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$`

func bamboo(s *scan) error {
	t := s.Target
	base := "https://" + t.Slug + ".bamboohr.com/careers"
	if !matches(`^[a-z0-9-]+$`, t.Slug) || t.ListingURL != base+"/list" || !t.apply(base) || t.MaxJobs > 20 || t.MaxPages != 1 {
		return errIdentity
	}
	m, e := s.fetch(t.ListingURL, nil)
	if e != nil {
		return e
	}
	rows := array(m["result"])
	if rows == nil || integer(at(m, "meta.totalCount")) != len(rows) {
		return errSchema
	}
	if e := atomicCheck(m, len(rows)); e != nil {
		return e
	}
	s.verified()
	for i, x := range rows {
		id, title := field(x, "id"), field(x, "jobOpeningName")
		if !matches(`^\d+$`, id) || title == "" {
			return errRecord
		}
		link := base + "/" + id
		d := obj(x)
		j := t.job("bamboohr:"+t.Slug, id, title, "", link)
		j.Raw = Object{"platform": "bamboohr", "source_posted_at": d["datePosted"]}
		if i < t.MaxJobs {
			r, e := s.detail(link + "/detail")
			if e == errLimit || e == errIdentity {
				return e
			}
			if e != nil {
				s.Rejected++
			} else {
				detail, e := r.object()
				if e != nil {
					return e
				}
				d = obj(at(detail, "result.jobOpening"))
				if field(d, "jobOpeningName") != title || fold(field(d, "jobOpeningStatus")) != "open" || strings.TrimRight(field(d, "jobOpeningShareUrl"), "/") != link {
					return errIdentity
				}
				j.Raw["employment_status"] = field(d, "employmentStatusLabel")
				if d["datePosted"] != nil {
					j.Raw["source_posted_at"] = d["datePosted"]
				}
			}
		}
		for _, loc := range []any{d["atsLocation"], obj(x)["atsLocation"], d["location"], obj(x)["location"]} {
			j.Location = strings.Join(unique(field(loc, "city"), field(loc, "state", "province"), field(loc, "country", "addressCountry")), ", ")
			if j.Location != "" {
				break
			}
		}
		j.Updated = field(d, "datePosted")
		j.Description = field(d, "description")
		j.Departments = unique(first(field(d, "departmentLabel"), field(x, "departmentLabel")))
		j.Offices = unique(j.Location)
		if e = s.add(j); e != nil {
			return e
		}
	}
	s.atomic()
	return nil
}

func clearCompany(s *scan) error {
	t := s.Target
	api := "https://careers-api.clearcompany.com/v1/" + t.SiteID
	if !matches(uuidPattern, t.SiteID) || t.EndpointURL != api || !HTTPS(t.CareersURL) || t.MaxPages > 2 {
		return errIdentity
	}
	return s.counted(20, func(off int) ([]any, int, error) {
		m, e := s.fetch(api, Object{"pageIndex": off / 20, "pageSize": 20, "source": ""})
		if e != nil {
			return nil, 0, e
		}
		rows := array(m["results"])
		if integer(m["currentPageIndex"]) != off/20 || integer(m["currentPageCount"]) != len(rows) {
			return nil, 0, errConflict
		}
		return rows, integer(m["totalCount"]), nil
	}, func(m Object) (Job, error) {
		id, brand, link := field(m, "id"), field(m, "brandName"), field(m, "applyLink")
		if !matches(uuidPattern, id) || fold(brand) != fold(t.Name) || !t.apply(link) || !strings.Contains(fold(link), fold(id)) {
			return Job{}, errIdentity
		}
		j := t.job("clearcompany:"+t.SiteID, id, field(m, "positionTitle"), field(m, "location"), link)
		j.Updated = field(m, "postedDate", "openDate")
		j.Description = field(m, "description")
		j.Offices = unique(first(field(m, "officeName"), j.Location))
		j.Departments = unique(field(m, "departmentName"))
		j.Raw = Object{"platform": "clearcompany", "brand_name": brand, "source_posted_at": m["postedDate"]}
		return j, nil
	})
}
func hibob(s *scan) error {
	t := s.Target
	base := strings.TrimRight(t.CareersURL, "/")
	if t.EndpointVariant != "career_site_job_ads_v1" || base != "https://"+t.Slug+".careers.hibob.com" || !t.apply(base) || t.EndpointURL != base+"/api/job-ad" || t.IdentityRegex == "" {
		return errIdentity
	}
	site, e := s.fetch(base+"/api/career-site", nil)
	if e != nil {
		return e
	}
	if site["isPublished"] != true || site["isBobCareerSite"] != true || !matches("^(?:"+t.IdentityRegex+")$", field(site, "companyName")) {
		return errIdentity
	}
	m, e := s.fetch(t.EndpointURL, nil)
	if e != nil {
		return e
	}
	rows := array(m["jobAdDetails"])
	if rows == nil {
		return errSchema
	}
	if len(rows) > 1000 {
		return errLimit
	}
	if e = atomicCheck(m, len(rows)); e != nil {
		return e
	}
	src := "hibob:" + fold(t.Slug)
	for _, x := range rows {
		a := obj(x)
		id, place, country := fold(field(a, "id")), field(a, "site"), field(a, "country")
		date := dateOnly(field(a, "publishedAt"))
		if !matches(uuidPattern, id) || place == "" || country == "" || date == "" {
			return errRecord
		}
		page := base + "/jobs/" + id
		j := t.job(src, src+":"+id, clean(field(a, "title")), strings.Join(unique(place, country), ", "), page+"/apply")
		j.Offices = unique(place)
		j.Updated = date
		j.Departments = unique(field(a, "department"))
		j.Description = htmlText(field(a, "description"))
		j.Raw = Object{"platform": "hibob", "endpoint_variant": t.EndpointVariant, "id": id, "detail_url": page, "apply_url": j.URL, "employment_type": a["employmentType"], "workspace_type": a["workspaceType"]}
		if e = s.add(j); e != nil {
			return e
		}
	}
	slices.SortFunc(s.Jobs, func(a, b Job) int { return strings.Compare(b.Updated+b.ID, a.Updated+a.ID) })
	s.verified()
	s.atomic()
	return nil
}

func startDate(s *scan) error {
	t := s.Target
	h := host(t.CareersURL)
	origin := "https://" + h
	if !matches(`^[a-z0-9-]+\.startdate\.ca$`, h) || !t.apply(origin) || strings.TrimRight(t.CareersURL, "/") != origin || t.EndpointURL != "https://api.startdate.ca/jobs/active?page=candidate_dashboard" || t.MaxPages != 1 || t.JobAttributionRegex == "" {
		return errIdentity
	}
	r, e := s.request("GET", t.EndpointURL, nil, map[string]string{"Origin": origin}, true)
	if e != nil {
		return e
	}
	var rows []Object
	if !decode(r.body, &rows) || rows == nil {
		return errSchema
	}
	if len(rows) > 500 {
		return errLimit
	}
	locale := first(t.Locale, "en")
	for _, a := range rows {
		id := field(a, "id")
		evidence := strings.Join([]string{field(a, "summary.en", "summary"), field(a, "description.en", "description"), strings.Join(labels(a["category_division"], "name.en"), " ")}, " ")
		if array(a["category_division"]) == nil || !matches(t.JobAttributionRegex, evidence) {
			return errIdentity
		}
		if !matches(`^\d+$`, id) || number(id) < 1 || a["is_internal"] != false || fold(field(a, "status")) != "active" {
			return errRecord
		}
		j := t.job("startdate:"+h, id, field(a, "name."+locale, "name.en", "name"), strings.Join(unique(field(a, "location.city"), field(a, "location.province")), ", "), origin+"/#/career/info/job-list/"+id+"?language="+locale)
		j.Updated = dateOnly(field(a, "start_date"))
		j.Departments = labels(a["category_display"], "name."+locale)
		j.Offices = unique(j.Location)
		j.Description = field(a, "description."+locale, "description.en", "description")
		j.Raw = Object{"platform": "startdate", "requisition_number": a["requisition_number"]}
		if e = s.add(j); e != nil {
			return e
		}
	}
	s.verified()
	s.atomic()
	return nil
}
