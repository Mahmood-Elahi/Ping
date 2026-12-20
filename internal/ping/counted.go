package ping

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

// counted accepts provider-validated pages. No empty or short page overrides the total.
func (s *scan) counted(size int, fetch func(int) ([]any, int, error), parse func(Object) (Job, error)) error {
	seen := map[string]bool{}
	for offset := 0; ; offset += size {
		rows, n, e := fetch(offset)
		if e != nil {
			return e
		}
		if rows == nil || len(rows) > size {
			return errSchema
		}
		if e = s.total(n); e != nil {
			return e
		}
		if offset+len(rows) > n {
			return errConflict
		}
		if n > 20000 {
			return errLimit
		}
		page := map[string]bool{}
		for _, x := range rows {
			a := obj(x)
			if a == nil {
				return errSchema
			}
			j, e := parse(a)
			if e != nil {
				return e
			}
			key := fold(j.ID)
			if page[key] {
				return errRecord
			}
			if seen[key] {
				return errMutation
			}
			page[key] = true
			seen[key] = true
			if e = s.add(j); e != nil {
				return e
			}
		}
		s.verified()
		if len(s.Jobs) == n {
			return nil
		}
		if len(rows) < size {
			return errConflict
		}
	}
}
func dateOnly(v string) string {
	for _, layout := range []string{time.RFC3339Nano, time.DateOnly, "2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		if t, e := time.Parse(layout, v); e == nil {
			return t.Format(time.DateOnly)
		}
	}
	return ""
}
func oracle(s *scan) error {
	t := s.Target
	h := host(t.EndpointURL)
	u, e := url.Parse(t.CareersURL)
	if e != nil || !HTTPS(t.CareersURL) || !strings.Contains(u.Path, "/sites/") || !strings.Contains(u.Path, "/"+t.Locale+"/") || !matches(`/(jobs|requisitions)/?$`, u.Path) || (!strings.HasSuffix(h, ".oraclecloud.com") && !allowed(t.EndpointURL, t.AllowedSourceHosts...)) || strings.TrimSuffix(t.EndpointURL, "/") != "https://"+h+"/hcmRestApi/resources/latest/recruitingCEJobRequisitions" || !matches(`^[a-z0-9_-]+$`, t.SiteNumber) {
		return errIdentity
	}
	base := re(`/(jobs|requisitions)/?$`).ReplaceAllString(u.Path, "/job/")
	return s.counted(24, func(off int) ([]any, int, error) {
		finder := fmt.Sprintf("findReqs;siteNumber=%s,facetsList=NONE,limit=24,offset=%d,sortBy=POSTING_DATES_DESC", t.SiteNumber, off)
		m, e := s.fetch(t.EndpointURL, Object{"finder": finder, "onlyData": "true", "expand": "requisitionList.secondaryLocations"})
		if e != nil {
			return nil, 0, e
		}
		a := obj(at(m, "items.0"))
		if len(array(m["items"])) != 1 || integer(a["Offset"]) != off || integer(a["Limit"]) != 24 || field(a, "SiteNumber") != t.SiteNumber {
			return nil, 0, errIdentity
		}
		return array(a["requisitionList"]), integer(a["TotalJobsCount"]), nil
	}, func(m Object) (Job, error) {
		id := field(m, "Id")
		locs := []string{field(m, "PrimaryLocation")}
		if m["secondaryLocations"] != nil && array(m["secondaryLocations"]) == nil {
			return Job{}, errSchema
		}
		for _, l := range array(m["secondaryLocations"]) {
			if obj(l) == nil && str(l) == "" {
				return Job{}, errSchema
			}
			locs = append(locs, first(field(l, "Name"), str(l)))
		}
		locs = unique(locs...)
		j := t.job("oracle_recruiting:"+h+":"+fold(t.SiteNumber), id, field(m, "Title"), strings.Join(locs, " | "), "https://"+u.Host+base+url.PathEscape(id))
		j.Offices = locs
		j.Departments = unique(field(m, "Department"), field(m, "JobFunction"), field(m, "JobFamily"), field(m, "Organization"))
		j.Description = strings.Join(unique(field(m, "ShortDescriptionStr"), field(m, "ExternalResponsibilitiesStr"), field(m, "ExternalQualificationsStr")), "\n\n")
		j.Updated = dateOnly(field(m, "PostedDate"))
		if j.Updated == "" && field(m, "PostedDate") != "" {
			return Job{}, errRecord
		}
		j.Raw = Object{"platform": "oracle_recruiting", "requisition": m}
		return j, nil
	})
}

func apple(s *scan) error {
	t := s.Target
	if fold(t.Name) != "apple" || t.EndpointURL != "https://jobs.apple.com/api/v1/search" || t.EndpointVariant != "apple_search_api_v1" || len(t.AllowedApplyHosts) != 1 || !t.apply(t.EndpointURL) || t.MaxPages > 3 || t.MaxJobs > 20 || t.MaxResponseBytes > 3000000 {
		return errIdentity
	}
	return s.counted(20, func(off int) ([]any, int, error) {
		m, e := s.send(t.EndpointURL, Object{"query": "", "locale": first(t.Locale, "en-us"), "page": 1 + off/20, "sort": "newest", "filters": Object{"locations": []string{"postLocation-USA", "postLocation-CAN"}}, "format": Object{"longDate": "MMMM D, YYYY", "mediumDate": "MMM D, YYYY"}})
		return array(at(m, "res.searchResults")), integer(at(m, "res.totalRecords")), e
	}, func(m Object) (Job, error) {
		id := field(m, "id")
		key := id
		if strings.HasPrefix(id, "PIPE-") {
			key = field(m, "positionId")
		}
		slug, team, code := field(m, "transformedPostingTitle"), field(m, "team.teamName"), field(m, "team.teamCode")
		locale := fold(first(field(m, "localeInfo.defaultLocaleCode"), t.Locale, "en-us"))
		if id != field(m, "reqId") || m["postExternal"] != true || !matches(`^[a-z0-9][a-z0-9-]{0,99}$`, id) || !matches(`^[a-z0-9][a-z0-9-]{0,99}$`, key) || !re(`^(?:[a-z0-9-]|%[0-9A-Fa-f]{2}){1,240}$`).MatchString(slug) || !matches(`^[a-z]{2}-[a-z]{2}$`, locale) || team == "" || !re(`^[A-Z0-9_-]{1,32}$`).MatchString(code) {
			return Job{}, errRecord
		}
		locs := labels(m["locations"], "name")
		if len(locs) == 0 {
			return Job{}, errRecord
		}
		for _, l := range array(m["locations"]) {
			if field(l, "name") == "" {
				return Job{}, errRecord
			}
		}
		const src = "browser_rendered_html:jobs.apple.com"
		j := t.job(src, src+":"+key, clean(field(m, "postingTitle")), strings.Join(locs, " | "), "https://jobs.apple.com/"+locale+"/details/"+key+"/"+slug+"?team="+code)
		j.Departments = unique(team)
		j.Offices = locs
		j.Updated = field(m, "postDateInGMT", "postingDate")
		j.Description = field(m, "jobSummary")
		j.Raw = Object{"platform": "apple_search_api", "requisition_id": id, "position_id": field(m, "positionId"), "team_code": code, "job_type": field(m, "type"), "home_office": m["homeOffice"]}
		return j, nil
	})
}

func eightfold(s *scan) error {
	t := s.Target
	h := host(t.EndpointURL)
	if t.EndpointVariant != "pcsx" || !matches(`^[a-z0-9.-]+\.[a-z]{2,}$`, t.OrganizationID) || strings.TrimRight(t.CareersURL, "/") != "https://"+h+"/careers" || t.EndpointURL != "https://"+h+"/api/pcsx/search" {
		return errIdentity
	}
	return s.counted(10, func(off int) ([]any, int, error) {
		m, e := s.fetch(t.EndpointURL, Object{"domain": t.OrganizationID, "query": "", "location": "", "start": off})
		if e != nil {
			return nil, 0, e
		}
		if integer(m["status"]) != 200 {
			return nil, 0, errSchema
		}
		return array(at(m, "data.positions")), integer(at(m, "data.count")), nil
	}, func(m Object) (Job, error) {
		link := strings.Split(absolute(strings.TrimRight(t.CareersURL, "/")+"/", field(m, "positionUrl")), "#")[0]
		pos := capture(`/careers/job/([0-9]+)/*$`, link)
		if !allowed(link, h) || pos == "" || !strings.HasPrefix(link, "https://"+h+"/careers/job/") {
			return Job{}, errIdentity
		}
		id := first(field(m, "atsJobId", "displayJobId"), pos)
		src := "eightfold:" + h
		locs := labels(m["locations"], "")
		if len(locs) == 0 {
			locs = labels(m["standardizedLocations"], "")
		}
		var modes []string
		for _, v := range unique(field(m, "workLocationOption"), field(m, "locationFlexibility")) {
			if matches("remote|hybrid", v) {
				modes = append(modes, cases.Title(language.English).String(strings.ToLower(strings.ReplaceAll(v, "_", " "))))
			}
		}
		location := strings.Join(locs, " | ")
		mode := strings.Join(modes, " / ")
		if mode != "" && !strings.Contains(fold(location), fold(mode)) {
			location = strings.Join(unique(location, mode), " | ")
		}
		j := t.job(src, src+":"+id, clean(field(m, "name")), location, link)
		j.Offices = locs
		j.Departments = unique(field(m, "department"))
		j.Description = htmlText(field(m, "jobDescription", "description", "job_description"))
		j.Updated = dateOnly(field(m, "postedTs"))
		if n := integer(m["postedTs"]); n >= 0 && n <= 253402300799 {
			j.Updated = time.Unix(int64(n), 0).UTC().Format(time.DateOnly)
		}
		j.Raw = Object{"platform": "eightfold", "endpoint_variant": t.EndpointVariant, "organization_id": t.OrganizationID, "external_job_id": id, "position_id": pos, "position": m}
		return j, nil
	})
}
