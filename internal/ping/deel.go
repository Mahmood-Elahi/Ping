package ping

import (
	"net/url"
	"strings"
)

func schemaObject(doc *node, kind string) (Object, error) {
	var result Object
	for _, n := range selectAll(doc, `script[type="application/ld+json"]`) {
		var data any
		if !decode(content(n), &data) {
			return nil, errSchema
		}
		if field(data, "@type") == kind {
			if result != nil {
				return nil, errSchema
			}
			result = obj(data)
		}
	}
	if result == nil {
		return nil, errSchema
	}
	return result, nil
}
func deel(s *scan) error {
	t := s.Target
	root := strings.TrimRight(t.ListingURL, "/")
	if t.EndpointVariant != "schema_org_itemlist_jobposting_v1" || t.MaxPages != 1 || t.MaxJobs > 20 || t.Tenant == "" || !t.apply(root) || root != "https://"+host(root)+"/"+t.Tenant {
		return errIdentity
	}
	r, e := s.get(t.ListingURL, nil)
	if e != nil {
		return e
	}
	doc := document(r.body)
	org, e := schemaObject(doc, "Organization")
	company := field(org, "name")
	if e != nil || !matches("^(?:"+t.IdentityRegex+")$", company) || strings.TrimRight(field(org, "url"), "/") != root {
		return errIdentity
	}
	list, e := schemaObject(doc, "ItemList")
	rows := array(list["itemListElement"])
	if e != nil || rows == nil {
		return errSchema
	}
	if e = atomicCheck(list, len(rows)); e != nil {
		return e
	}
	if n, ok := list["numberOfItems"]; ok && integer(n) != len(rows) || one(doc, `a[rel=next],a.load-more:not([disabled])`) != nil {
		return errConflict
	}
	s.verified()
	src := "deel:" + t.Tenant
	seen := map[string]bool{}
	for i, x := range rows {
		link := field(x, "url")
		u, e := url.Parse(link)
		if e != nil || !allowed(link, host(root)) || at(x, "@type") != "ListItem" || integer(at(x, "position")) != i+1 {
			return errIdentity
		}
		id := fold(capture(`/job-details/([^/]+)/overview/?$`, u.Path))
		if !matches(rfc4122ID, id) || !strings.HasPrefix(link, root+"/job-details/") || seen[id] {
			return errIdentity
		}
		seen[id] = true
	}
	for i, x := range rows {
		link := field(x, "url")
		id := fold(capture(`/job-details/([^/]+)/overview/?(?:[?#]|$)`, link))
		key := src + ":" + id
		if i >= t.MaxJobs {
			s.unreadable(src, key, errLimit)
			continue
		}
		r, e := s.detail(link)
		if e != nil {
			if e == errLimit {
				return e
			}
			s.unreadable(src, key, e)
			continue
		}
		posting, e := schemaObject(document(r.body), "JobPosting")
		canonical := strings.TrimRight(field(posting, "url"), "/")
		if e != nil || canonical != strings.TrimRight(link, "/") || fold(field(posting, "identifier.value")) != id || field(posting, "hiringOrganization.name") != company || posting["directApply"] != true {
			s.unreadable(src, key, errIdentity)
			continue
		}
		var locs []string
		for _, v := range array(posting["jobLocation"]) {
			a := obj(at(v, "address"))
			locs = append(locs, strings.Join(unique(field(a, "streetAddress"), field(a, "addressLocality"), field(a, "addressRegion"), field(a, "postalCode"), field(a, "addressCountry")), ", "))
		}
		locs = unique(locs...)
		if posting["jobLocationType"] == "TELECOMMUTE" {
			for _, name := range labels(posting["applicantLocationRequirements"], "name") {
				locs = append(locs, "Remote - "+name)
			}
			if len(locs) == 0 {
				locs = append(locs, "Remote")
			}
		}
		if len(locs) == 0 || field(posting, "title") == "" {
			s.unreadable(src, key, errRecord)
			continue
		}
		j := t.job(src, key, field(posting, "title"), strings.Join(locs, " | "), canonical)
		date := field(posting, "datePosted")
		j.Updated = capture(`^(\d{4}-\d{2}-\d{2})`, date)
		j.Offices = locs
		j.Description = field(posting, "description")
		employment := posting["employmentType"]
		if employment == nil {
			employment = []any{}
		}
		j.Raw = Object{"platform": "deel", "endpoint_variant": t.EndpointVariant, "external_job_id": id, "source_posted_at": date, "employment_type": employment}
		if e = s.hydrated(j); e != nil {
			return e
		}
	}
	if len(rows) > t.MaxJobs {
		return errLimit
	}
	s.atomic()
	return nil
}
