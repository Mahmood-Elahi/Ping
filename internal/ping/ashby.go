package ping

import (
	"strings"
)

func ashby(s *scan) error {
	t := s.Target
	api := t.EndpointVariant == "posting_api_v1"
	ouster := t.EndpointVariant == "ouster_initial_jobs"
	board := "https://jobs.ashbyhq.com/" + t.Slug
	endpoint := board
	if !matches(`^[a-z0-9][a-z0-9._-]{0,99}$`, t.Slug) || t.MaxJobs > 10000 || !contains(t.EndpointVariant, "", "posting_api_v1", "ouster_initial_jobs") || t.MaxResponseBytes > 16000000 || !api && t.MaxResponseBytes > 3000000 {
		return errIdentity
	}
	if api {
		endpoint = "https://api.ashbyhq.com/posting-api/job-board/" + t.Slug
		if strings.TrimSuffix(t.EndpointURL, "/") != endpoint || !allowed(endpoint, t.AllowedSourceHosts...) {
			return errIdentity
		}
	}
	if ouster || fold(t.Name) == "ouster" || fold(t.Slug) == "ouster" {
		if t.Slug != "Ouster" || t.Name != "Ouster" || t.SourceScope != "default" || t.InventoryAuthority != "discovery_only" || t.CareersURL != "https://ouster.com/company/careers" || t.SearchURL != board || t.MaxPages != 1 || !t.apply(board) || !allowed(t.EndpointURL, t.AllowedSourceHosts...) || !api && !ouster {
			return errIdentity
		}
		if ouster {
			endpoint = t.CareersURL
			if endpoint != t.EndpointURL {
				return errIdentity
			}
		}
	}
	r, e := s.get(endpoint, nil)
	if e != nil {
		return e
	}
	var rows []any
	teams := map[string]string{}
	hosted := false
	switch {
	case ouster:
		doc := document(r.body)
		data := script(doc, "script#__NEXT_DATA__")
		if attr(one(doc, "link[rel=canonical]"), "href") != endpoint || one(doc, `a[href="`+board+`"]`) == nil || compact(data["query"]) != `{"uri":["company","careers"]}` || data["locale"] != "en" || data["isFallback"] != false {
			return errIdentity
		}
		for _, v := range array(at(data, "props.pageProps.sections")) {
			if field(v, "sectionContent._type") == "ouster.pageBuilder.section.openJobPositions" {
				if rows != nil {
					return errSchema
				}
				rows = array(at(v, "sectionContent.initialJobs"))
			}
		}
	case api || strings.HasPrefix(strings.TrimSpace(r.body), "{"):
		m, e := r.object()
		if e != nil {
			return e
		}
		rows = array(m["jobs"])
		if api && (len(m) != 2 || m["apiVersion"] != "1") {
			return errSchema
		}
		if e = atomicCheck(m, len(rows)); e != nil {
			return e
		}
	default:
		hosted = true
		data := embedded(r.body, "window.__appData = ")
		if fold(field(data, "organization.hostedJobsPageSlug")) != fold(t.Slug) {
			return errIdentity
		}
		b := obj(data["jobBoard"])
		rows = array(b["jobPostings"])
		if e = atomicCheck(b, len(rows)); e != nil {
			return e
		}
		if array(b["teams"]) == nil {
			return errSchema
		}
		for _, team := range array(b["teams"]) {
			id, name := fold(field(team, "id")), field(team, "externalName", "name")
			if id == "" || name == "" || teams[id] != "" {
				return errSchema
			}
			teams[id] = name
		}
	}
	if rows == nil || t.Slug == "Ouster" && len(rows) == 0 {
		return errSchema
	}
	seen := map[string]bool{}
	var jobs []Job
	for _, x := range rows {
		m := obj(x)
		id := field(m, "id")
		link := board + "/" + id
		if !matches(`^[a-z0-9][a-z0-9_-]{0,199}$`, id) || seen[fold(id)] || field(m, "title") == "" {
			return errRecord
		}
		if m["isConfidential"] == true || m["isListed"] == false || !t.apply(link, "jobs.ashbyhq.com") {
			return errIdentity
		}
		if t.Slug == "Ouster" && (!matches(`^[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}$`, id) || field(m, "location") == "" || m["applyUrl"] != link+"/application") {
			return errIdentity
		}
		seen[fold(id)] = true
		j := t.job("ashby:"+t.Slug, id, field(m, "title"), field(m, "location"), link)
		j.Raw = Object{"platform": "ashby", "external_job_id": id, "source_posted_at": null(field(m, "publishedDate", "publishedAt")), "source_last_published_at": m["publishedAt"], "employmentType": m["employmentType"], "workplaceType": m["workplaceType"]}
		if hosted {
			team := field(m, "teamId")
			if team != "" && teams[fold(team)] == "" {
				return errSchema
			}
			j.Raw["teamId"] = null(team)
			j.Departments = unique(teams[fold(team)])
			if array(m["secondaryLocations"]) == nil {
				return errSchema
			}
			locs := []string{field(m, "locationName")}
			for _, l := range array(m["secondaryLocations"]) {
				if field(l, "locationName") == "" {
					return errSchema
				}
				locs = append(locs, field(l, "locationName"))
			}
			j.Offices = unique(locs...)
			j.Location = strings.Join(j.Offices, " | ")
		} else {
			if !ouster && field(m, "jobUrl") != link || api && (m["isListed"] != true || m["applyUrl"] != link+"/application") {
				return errIdentity
			}
			j.Updated = field(m, "publishedDate", "publishedAt")
			j.Departments = unique(field(m, "department"))
			j.Offices = unique(j.Location)
			if !ouster {
				j.Description = field(m, "descriptionPlain", "description")
			}
		}
		jobs = append(jobs, j)
	}
	s.verified()
	if len(jobs) > t.MaxJobs || hosted && len(jobs) > 20 {
		if err := s.priorities(jobs); err != nil {
			return err
		}
	}
	selected, selErr := s.selectJobs(jobs, t.MaxJobs, "")
	if selErr != nil {
		return selErr
	}
	enrich := map[string]bool{}
	if hosted {
		details, err := s.selectJobs(selected, 20, "")
		if err != nil {
			return err
		}
		for _, j := range details {
			enrich[j.ID] = true
		}
	}
	for _, j := range selected {
		if enrich[j.ID] {
			r, e := s.detail(j.URL)
			if e != nil {
				if e == errLimit || e == errIdentity {
					return e
				}
				s.Rejected++
				if s.HTTPStatus == 429 || r.header.Get("Retry-After") != "" {
					enrich = nil
				}
			} else {
				if len(r.body) > 1000000 {
					return errLimit
				}
				data := embedded(r.body, "window.__appData = ")
				d := obj(data["posting"])
				if fold(field(data, "organization.hostedJobsPageSlug")) != fold(t.Slug) || field(d, "id") != j.ID || field(d, "title") == "" || d["isConfidential"] == true || d["isListed"] == false {
					return errIdentity
				}
				j.Description = field(d, "descriptionHtml")
				if dep := field(d, "departmentExternalName", "departmentName"); dep != "" {
					j.Departments = unique(dep)
				}
				offices := unique(append([]string{field(d, "locationName")}, labels(d["secondaryLocationNames"], "")...)...)
				if len(offices) > 0 {
					j.Offices = offices
				}
				j.Raw["employmentType"] = d["employmentType"]
				j.Raw["workplaceType"] = d["workplaceType"]
				j.Raw["teamNames"] = labels(d["teamNames"], "")
			}
		}
		if e := s.add(j); e != nil {
			return e
		}
	}
	s.Total = ptr(len(rows))
	if ouster {
		s.Stop = "corporate_snapshot"
		return errUnproven
	}
	if len(rows) >= t.MaxJobs {
		return errLimit
	}
	s.atomic()
	return nil
}
