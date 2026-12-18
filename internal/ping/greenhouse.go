package ping

import (
	"net/url"
	"slices"
	"strings"
)

func prioritize(jobs []Job, limit int) []Job {
	ordered := slices.Clone(jobs)
	if len(ordered) > limit {
		slices.SortStableFunc(ordered, func(a, b Job) int { return priority(a) - priority(b) })
		ordered = ordered[:limit]
	}
	return ordered
}
func priority(j Job) int {
	score := 4
	if matches(`\b(intern(ship)?s?|student|co[- ]?op|undergraduate|summer analyst|industrial placement)\b`, j.Title+" "+compact(j.Raw["greenhouse_metadata"])) {
		score = 0
	}
	if matches(`\b(Canada|Vancouver|Toronto|Calgary|Ottawa|Montreal|Edmonton|Waterloo)\b`, j.Location) {
		return score
	}
	if matches(`\b(USA|US|United States|CA|NY|WA|TX)\b`, j.Location) {
		return score + 1
	}
	return score + 2
}
func intersects(a, b []string) bool {
	for _, x := range a {
		for _, y := range b {
			if strings.EqualFold(x, y) {
				return true
			}
		}
	}
	return false
}
func greenhouse(s *scan) error {
	t := s.Target
	strict := t.EndpointVariant == "boards_api_v1_strict"
	if !matches(`^[a-z0-9_-]+$`, t.Slug) || t.MaxJobs > 10000 || t.MaxResponseBytes > 5000000 || !contains(t.EndpointVariant, "", "boards_api_v1", "boards_api_v1_strict") || (t.JobAttributionField == "") != (t.JobAttributionRegex == "") {
		return errIdentity
	}
	if t.ApplyURLTemplate != "" && (!strict || !matches(`^https://[^?#]+[?][a-z][a-z0-9_-]{0,63}=\{id\}$`, t.ApplyURLTemplate) || !t.apply(t.ApplyURLTemplate)) {
		return errIdentity
	}
	base := "https://boards-api.greenhouse.io/v1/boards/" + t.Slug
	m, e := s.fetch(base+"/jobs", nil)
	if e != nil {
		return e
	}
	rows := array(m["jobs"])
	if rows == nil {
		return errSchema
	}
	if e = atomicCheck(m, len(rows)); e != nil {
		return e
	}
	permitted := map[string]bool{}
	if len(t.DepartmentAllowlist) > 0 {
		depts, e := s.fetch(base+"/departments", nil)
		if e != nil {
			return e
		}
		if array(depts["departments"]) == nil {
			return errSchema
		}
		for _, d := range array(depts["departments"]) {
			a := array(obj(d)["jobs"])
			if a == nil {
				return errSchema
			}
			if intersects([]string{field(d, "name")}, t.DepartmentAllowlist) {
				for _, x := range a {
					if field(x, "id") == "" || field(x, "title") == "" {
						return errRecord
					}
					permitted[field(x, "id")] = true
				}
			}
		}
	}
	s.verified()
	seen := map[string]bool{}
	var jobs []Job
	for _, item := range rows {
		a := obj(item)
		id := field(a, "id")
		title := field(a, "title")
		link := field(a, "absolute_url")
		if t.ApplyURLTemplate == "" && strings.HasPrefix(link, "http://") {
			link = "https://" + link[7:]
		}
		u, e := url.Parse(link)
		if e != nil || !HTTPS(link) || u.Port() != "" || !matches(`^[a-z0-9_-]+$`, id) || title == "" {
			return errRecord
		}
		ok := t.apply(link, "boards.greenhouse.io", "job-boards.greenhouse.io") && u.Path == "/"+t.Slug+"/jobs/"+id && u.RawQuery == "" && u.Fragment == ""
		if t.ApplyURLTemplate != "" {
			ok = matches(`^[0-9]+$`, id) && link == strings.ReplaceAll(t.ApplyURLTemplate, "{id}", id)
		}
		if !ok {
			if strict {
				return errIdentity
			}
			s.Identity = "unproven"
		}
		if seen[fold(id)] || seen[fold(link)] {
			return errRecord
		}
		seen[fold(id)] = true
		seen[fold(link)] = true
		if len(t.DepartmentAllowlist) > 0 && !permitted[id] {
			continue
		}
		if a["location"] != nil && obj(a["location"]) == nil || a["metadata"] != nil && array(a["metadata"]) == nil {
			return errSchema
		}
		named := Object{}
		for _, v := range array(a["metadata"]) {
			k := field(v, "name")
			if k == "" {
				return errSchema
			}
			val := obj(v)["value"]
			if prior, ok := named[k]; ok {
				arr := array(prior)
				if arr == nil {
					arr = []any{prior}
				}
				val = append(arr, val)
			}
			named[k] = val
		}
		a["greenhouse_metadata"] = named
		if t.JobAttributionField != "" {
			v := at(a, t.JobAttributionField)
			vs := array(v)
			if vs == nil {
				vs = []any{v}
			}
			include, exclude := false, false
			for _, part := range vs {
				include = include || matches("^(?:"+t.JobAttributionRegex+")$", str(part))
				exclude = exclude || matches(t.JobAttributionExcludeRegex, str(part))
			}
			if !include || exclude {
				continue
			}
		}
		j := t.job("greenhouse:"+t.Slug, id, title, field(a, "location.name"), link)
		j.Raw = a
		j.Updated = field(a, "updated_at")
		jobs = append(jobs, j)
	}
	selected := prioritize(jobs, t.MaxJobs)
	enrich := map[string]bool{}
	for _, j := range prioritize(selected, 20) {
		enrich[j.ID] = !t.SelectiveDetailEnrichment || priority(j) < 4
	}
	for _, j := range selected {
		d := j.Raw
		if _, expanded := d["content"]; !expanded && enrich[j.ID] {
			r, e := s.detail(base + "/jobs/" + j.ID)
			if e == stale {
				return errMutation
			}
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
				d, e = r.object()
				if e != nil || field(d, "id") != j.ID {
					return errRecord
				}
			}
		}
		for _, k := range []string{"departments", "offices"} {
			if d[k] != nil && array(d[k]) == nil {
				return errSchema
			}
			for _, part := range array(d[k]) {
				if obj(part) == nil {
					return errSchema
				}
			}
		}
		j.Departments = labels(d["departments"], "name")
		j.Offices = labels(d["offices"], "name")
		j.Description = field(d, "content")
		if len(t.DepartmentAllowlist) > 0 {
			if len(j.Departments) == 0 {
				j.Departments = t.DepartmentAllowlist
			} else if !intersects(j.Departments, t.DepartmentAllowlist) {
				return errConflict
			}
		}
		if e := s.add(j); e != nil {
			return e
		}
	}
	s.Total = ptr(len(jobs))
	if len(jobs) >= t.MaxJobs {
		return errLimit
	}
	s.atomic()
	return nil
}
