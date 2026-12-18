package ping

import (
	"net/url"
	"strings"
	"time"
)

func bytedance(s *scan) error {
	t := s.Target
	if t.EndpointVariant != "bytedance_supplier_search_v1" || t.EndpointURL != "https://jobs.bytedance.com/api/v1/public/supplier/search/job/posts" || !allowed(t.EndpointURL, t.AllowedSourceHosts...) || t.ApplyURLTemplate != "https://joinbytedance.com/search/{id}" || !t.apply("https://joinbytedance.com/") || t.MaxJobs > 2000 || t.MaxPages > 20 || t.PageSize > 100 || t.MaxResponseBytes > 3000000 {
		return errIdentity
	}
	r, e := s.detail(t.CareersURL)
	if e != nil {
		return e
	}
	if !matches(t.IdentityRegex, r.body) {
		return errIdentity
	}
	s.verified()
	h := map[string]string{"Accept": "application/json", "Accept-Language": "en-US", "Website-Path": "en", "X-Tt-Env": "boe_epam_api", "User-Agent": "job-radar/1.0 (read-only public careers scan)"}
	return s.counted(t.PageSize, func(offset int) ([]any, int, error) {
		p := Object{"recruitment_id_list": []string{}, "job_category_id_list": []string{}, "subject_id_list": []string{}, "location_code_list": []string{}, "keyword": "", "limit": t.PageSize, "offset": offset}
		r, e := s.request("POST", t.EndpointURL, p, h, true)
		if e != nil {
			return nil, 0, e
		}
		m, e := r.object()
		if e != nil || integer(m["code"]) != 0 || m["message"] != "ok" {
			return nil, 0, errSchema
		}
		n := integer(at(m, "data.count"))
		rows := array(at(m, "data.job_post_list"))
		if n > t.MaxJobs || n > t.PageSize*t.MaxPages {
			return nil, 0, errLimit
		}
		if len(rows) != min(t.PageSize, n-offset) {
			return nil, 0, errSchema
		}
		return rows, n, nil
	}, func(m Object) (Job, error) {
		id := field(m, "id")
		if !matches(`^[1-9][0-9]{10,24}$`, id) {
			return Job{}, errIdentity
		}
		chain := func(v any) []string {
			var names []string
			for x := obj(v); x != nil; x = obj(x["parent"]) {
				names = append(names, field(x, "i18n_name", "en_name", "name"))
			}
			return unique(names...)
		}
		locs := chain(m["city_info"])
		const src = "first_party_json:jobs.bytedance.com"
		j := t.job(src, src+":"+id, clean(field(m, "title")), strings.Join(locs, " | "), strings.ReplaceAll(t.ApplyURLTemplate, "{id}", id))
		j.Offices = locs
		j.Departments = chain(m["job_category"])
		j.Description = strings.TrimSpace(clean(field(m, "description")) + "\n\n" + clean(field(m, "requirement")))
		j.Raw = Object{"platform": "first_party_json", "endpoint_variant": t.EndpointVariant, "external_job_id": id}
		return j, nil
	})
}

func hawksearch(s *scan) error {
	t := s.Target
	h := host(t.EndpointURL)
	if t.EndpointVariant != "hawksearch_v2_search" || !matches(`^[a-f0-9]{32}$`, t.ClientGuid) || !matches(`^[a-z0-9-]+\.searchapi(?:-[a-z0-9-]+)?\.hawksearch\.com$`, h) || t.EndpointURL != "https://"+h+"/api/v2/search/" || !sameSet([]string{host(t.CareersURL), h}, t.AllowedSourceHosts) || len(t.AllowedApplyHosts) == 0 || t.PageSize > 100 || t.MaxPages > 5 || t.MaxJobs > 500 {
		return errIdentity
	}
	r, e := s.detail(t.CareersURL)
	if e != nil {
		return e
	}
	if !matches(t.IdentityRegex, r.body) || !strings.Contains(fold(r.body), fold(t.ClientGuid)) || !strings.Contains(fold(r.body), fold(t.EndpointURL)) || matches("captcha|access denied|challenge-platform|verify you are human", r.body) {
		return errIdentity
	}
	headers := map[string]string{"Accept": "application/json", "Content-Type": "application/json; charset=utf-8", "X-HawkSearch-ClientGuid": t.ClientGuid}
	requested := t.PageSize
	if requested == 16 {
		requested = 100
	}
	accepted := -1
	for page := 1; ; page++ {
		p := Object{"ClientData": Object{"UserAgent": nil, "VisitId": nil, "VisitorId": nil, "Custom": Object{"custom": first(t.Locale, "en")}}, "Keyword": "", "FacetSelections": Object{}, "PageNo": page, "IndexName": null(t.IndexName), "IgnoreSpellcheck": false, "IsInPreview": true, "ClientGuid": t.ClientGuid, "Is100CoverageTurnedOn": true, "MaxPerPage": requested}
		r, e := s.request("POST", t.EndpointURL, p, headers, true)
		if e != nil {
			return e
		}
		m, e := r.object()
		rows := array(m["Results"])
		n, size, pages := integer(at(m, "Pagination.NofResults")), integer(at(m, "Pagination.MaxPerPage")), integer(at(m, "Pagination.NofPages"))
		if e != nil || !hasType(r, "json") || rows == nil || integer(at(m, "Pagination.CurrentPage")) != page || size < 0 || n < 0 || n > 0 && size == 0 || pages != (n+size-1)/max(1, size) || len(rows) != min(n-len(s.Jobs), size) || page > 1 && size != accepted {
			return errSchema
		}
		accepted = size
		if e = s.total(n); e != nil {
			return e
		}
		for _, x := range rows {
			doc := obj(at(x, "Document"))
			id := field(x, "DocId")
			for _, k := range strings.Fields("jobrequisitionid title link externalapplyurl category jobfamily jobdescription created_moment") {
				if v := doc[k]; v != nil && (array(v) == nil || len(array(v)) > 1) {
					return errSchema
				}
			}
			link, detail := field(doc, "externalapplyurl.0"), field(doc, "link.0")
			if !matches(`^[a-z][a-z0-9_-]{5,63}$`, id) || id != field(doc, "jobrequisitionid.0") || !t.apply(link) || !allowed(detail, host(t.CareersURL)) {
				return errIdentity
			}
			for _, value := range []string{link, detail} {
				u, _ := url.Parse(value)
				if u.Fragment != "" || !strings.Contains(fold(u.Path), fold(id)) {
					return errIdentity
				}
			}
			loc := labels(doc["location"], "")
			if len(loc) == 0 {
				loc = labels(doc["primarylocation"], "")
			}
			if len(loc) == 0 {
				return errRecord
			}
			j := t.job("hawksearch_v2:"+h+":"+fold(t.ClientGuid), id, field(doc, "title.0"), strings.Join(loc, " | "), link)
			j.Offices = loc
			j.Departments = unique(field(doc, "category.0"), field(doc, "jobfamily.0"))
			j.Description = clean(htmlText(field(doc, "jobdescription.0")))
			j.Updated = dateOnly(field(doc, "created_moment.0"))
			j.Raw = Object{"platform": "hawksearch_v2", "endpoint_variant": t.EndpointVariant, "client_guid": t.ClientGuid, "detail_url": detail, "apply_url": link, "doc_id": id}
			if e = s.add(j); e != nil {
				return e
			}
		}
		// This candidate's original finalizer lacks reviewed ownership evidence.
		if page >= pages {
			return nil
		}
		if e = s.wait(s.ctx, 200*time.Millisecond); e != nil {
			return e
		}
	}
}
