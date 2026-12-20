package ping

import (
	"maps"
	"slices"
	"strings"
)

// Only a counted ItemList proves a collection. Standalone JobPosting
// documents can supply jobs without establishing completeness.
func (t Target) structuredJobs(doc *node, base string) ([]Job, bool, error) {
	var jobs []Job
	seen := map[string]int{}
	complete := false
	scripts := 0
	for _, n := range selectAll(doc, "script[type]") {
		if fold(attr(n, "type")) != "application/ld+json" {
			continue
		}
		scripts++
		var payload any
		raw := content(n)
		if attr(n, "src") != "" || scripts > min(t.MaxScripts, 20) || len(raw) > min(t.MaxScriptBytes, 1000000) || !decode(raw, &payload) {
			return nil, false, errSchema
		}
		stack := []any{payload}
		for visited := 0; len(stack) > 0; visited++ {
			if visited >= 10000 {
				return nil, false, errSchema
			}
			v := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			m := obj(v)
			children := array(v)
			if m != nil {
				kinds := stringsFrom(m["@type"], false)
				posting, list := false, false
				for _, k := range kinds {
					posting = posting || fold(k) == "jobposting"
					list = list || fold(k) == "itemlist"
				}
				if posting {
					j, e := t.structuredJob(base, m)
					if e != nil {
						return nil, false, e
					}
					if index, exists := seen[j.ID]; exists {
						if e = mergeCard(&jobs[index], j); e != nil {
							return nil, false, e
						}
					} else {
						seen[j.ID] = len(jobs)
						jobs = append(jobs, j)
					}
					continue
				}
				if elements, ok := m["itemListElement"]; list && ok {
					children = array(elements)
					if children == nil || integer(m["numberOfItems"]) != len(children) {
						return nil, false, errSchema
					}
					complete = true
				} else {
					for _, key := range slices.Sorted(maps.Keys(m)) {
						children = append(children, m[key])
					}
				}
			}
			for i := len(children) - 1; i >= 0; i-- {
				stack = append(stack, children[i])
			}
		}
	}
	return jobs, complete, nil
}
func (t Target) structuredJob(base string, m Object) (Job, error) {
	titles := unique(field(m, "title"), field(m, "name"))
	link := official(t, base, field(m, "url"))
	if len(titles) != 1 || link == "" {
		return Job{}, errIdentity
	}
	var ids []string
	for _, v := range itemsOf(m["identifier"]) {
		if v == nil {
			continue
		}
		if item := obj(v); item != nil {
			v = item["value"]
		}
		if !matches(`^[a-z0-9._:-]{1,200}$`, str(v)) {
			return Job{}, errRecord
		}
		ids = append(ids, str(v))
	}
	ids = unique(append(ids, listingID(t.ExternalIDRegex, link))...)
	if len(ids) > 1 {
		return Job{}, errIdentity
	}
	link = canonicalJobURL(link)
	external := first(ids...)
	if external == "" {
		external = digest(link)[:24]
	}
	var locs []string
	for _, v := range itemsOf(m["jobLocation"]) {
		if v == nil {
			continue
		}
		if address, ok := obj(v)["address"]; ok {
			v = address
		}
		if raw, ok := v.(string); ok {
			locs = append(locs, raw)
			continue
		}
		if obj(v) == nil {
			return Job{}, errRecord
		}
		parts := unique(field(v, "streetAddress"), field(v, "addressLocality"), field(v, "addressRegion"), field(v, "postalCode"), field(v, "addressCountry", "addressCountry.name"))
		locs = append(locs, strings.Join(parts, ", "))
	}
	locs = unique(append(locs, field(m, "jobLocationType"))...)
	src := t.Family() + ":" + fold(first(t.Slug, host(t.ListingURL)))
	j := t.job(src, src+":"+external, titles[0], strings.Join(locs, " | "), link)
	j.Updated = field(m, "datePosted")
	j.Offices = locs
	j.Departments = stringsFrom(m["occupationalCategory"], false)
	j.Raw = Object{"platform": t.Family(), "endpoint_variant": "json_ld_job_posting", "external_job_id": external, "source_posted_at": j.Updated, "work_modes": cardModes(locs, true)}
	return j, nil
}
