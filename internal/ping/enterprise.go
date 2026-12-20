package ping

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
)

func (t Target) attributed(text string) bool {
	return (t.JobAttributionRegex == "" || matches(t.JobAttributionRegex, text)) && !matches(t.JobAttributionExcludeRegex, text)
}
func city(a any) string {
	return strings.Join(unique(field(a, "city"), field(a, "state"), field(a, "country")), ", ")
}
func csod(s *scan) error {
	t := s.Target
	h := t.Tenant + ".csod.com"
	base := "https://" + h + "/ux/ats/careersite/" + t.SiteID + "/home"
	q := "?c=" + t.Tenant + "&lang=" + t.Locale
	if t.EndpointVariant != "mobile_career_site_external_search_v1" || !t.apply(base) || number(t.SiteID) < 1 || t.SearchURL != base+q || !matches(`^https://[a-z0-9.-]+\.api\.csod\.com/rec-job-search/external/jobs$`, t.EndpointURL) {
		return errIdentity
	}
	page, e := s.get(t.CareersURL, nil)
	if e != nil {
		return e
	}
	found := false
	for _, a := range selectAll(document(page.body), "a[href]") {
		if attr(a, "href") == t.SearchURL {
			found = true
		}
	}
	if !found || !matches(t.IdentityRegex, htmlText(page.body)) {
		return errIdentity
	}
	shell, e := s.get(t.SearchURL, nil)
	if e != nil {
		return e
	}
	var ctx Object
	if !decode(capture(`(?s)csod\.context\s*=\s*(\{.*?\})\s*;`, shell.body), &ctx) || ctx["corp"] != t.Tenant || ctx["cultureName"] != t.Locale || integer(ctx["cultureID"]) <= 0 || strings.TrimRight(field(ctx, "endpoints.cloud"), "/")+"/rec-job-search/external/jobs" != t.EndpointURL {
		return errIdentity
	}
	token := field(ctx, "token")
	parts := strings.Split(token, ".")
	if len(parts) != 3 || len(token) > 10000 {
		return errIdentity
	}
	payload, e := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	var claims Object
	if e != nil || !decode(string(payload), &claims) || claims["corp"] != t.Tenant || !matches(`^-[1-9]\d*$`, field(claims, "sub")) || !intersects([]string{"rec-job-search/external"}, strings.Split(field(claims, "rurls"), ";")) {
		return errIdentity
	}
	return s.counted(25, func(off int) ([]any, int, error) {
		p := Object{"careerSiteId": number(t.SiteID), "careerSitePageId": number(t.SiteID), "cultureId": ctx["cultureID"], "cultureName": t.Locale, "pageNumber": off/25 + 1, "pageSize": 25, "placeID": "", "postingsWithinDays": nil, "radius": nil, "searchText": ""}
		for _, key := range strings.Fields("cities countryCodes customFieldCheckboxKeys customFieldDropdowns customFieldRadios states") {
			p[key] = []any{}
		}
		r, e := s.request("POST", t.EndpointURL, p, map[string]string{"Authorization": "Bearer " + token, "Origin": "https://" + h, "Referer": t.SearchURL}, true)
		if e != nil {
			return nil, 0, e
		}
		m, e := r.object()
		if e != nil || m["status"] != "Success" {
			return nil, 0, errSchema
		}
		return array(at(m, "data.requisitions")), integer(at(m, "data.totalCount")), nil
	}, func(m Object) (Job, error) {
		id := field(m, "requisitionId")
		if integer(m["requisitionId"]) < 1 || array(m["locations"]) == nil {
			return Job{}, errRecord
		}
		locs := []string{}
		for _, l := range array(m["locations"]) {
			if obj(l) == nil {
				return Job{}, errRecord
			}
			locs = append(locs, city(l))
		}
		locs = unique(locs...)
		src := "cornerstone_csod:" + h + ":" + t.SiteID
		j := t.job(src, src+":"+id, field(m, "displayJobTitle"), strings.Join(locs, " | "), base+"/requisition/"+id+q)
		j.Offices = locs
		j.Description = clean(field(m, "externalDescription"))
		if date, e := time.Parse("01/02/2006", field(m, "postingEffectiveDate")); e == nil {
			j.Updated = date.Format(time.DateOnly)
		}
		j.Raw = Object{"platform": t.Platform, "endpoint_variant": t.EndpointVariant, "requisition_id": m["requisitionId"], "posting_expiration_date": field(m, "postingExpirationDate"), "detail_url": j.URL, "apply_url": j.URL}
		return j, nil
	})
}
func beesite(s *scan) error {
	t := s.Target
	size := t.PageSize
	if size == 10 {
		size = 20
	}
	if t.EndpointVariant != "gjb_search_v1" || !allowed(t.EndpointURL, t.AllowedSourceHosts...) || size > 20 || t.JobAttributionRegex == "" {
		return errIdentity
	}
	return s.counted(size, func(off int) ([]any, int, error) {
		data := fmt.Sprintf(`{"LanguageCode":"%s","SearchParameters":{"FirstItem":%d,"CountItem":%d,"Sort":[{"Criterion":"PublicationStartDate","Direction":"DESC"}],"MatchedObjectDescriptor":["ID","PositionID","PositionTitle","PositionURI","ApplyURI","PublicationStartDate","ParentOrganizationName","OrganizationName","PositionLocation.CityName","PositionLocation.CountryName","PositionLocation.CountryCode","PositionLocation.DisplayName"]},"SearchCriteria":[]}`, strings.ToUpper(first(t.Locale, "en")), off+1, size)
		m, e := s.fetch(t.EndpointURL, Object{"data": data})
		if e != nil {
			return nil, 0, e
		}
		a := obj(m["SearchResult"])
		rows := array(a["SearchResultItems"])
		if m["LanguageCode"] == nil || integer(a["SearchResultCount"]) != len(rows) {
			return nil, 0, errSchema
		}
		return rows, integer(a["SearchResultCountAll"]), nil
	}, func(x Object) (Job, error) {
		a := obj(x["MatchedObjectDescriptor"])
		id := field(a, "ID")
		link := field(a, "PositionURI")
		parent, org := field(a, "ParentOrganizationName"), field(a, "OrganizationName")
		if id == "" || id != field(x, "MatchedObjectId") || !t.apply(link) || !t.attributed(strings.Join(unique(parent, org), " | ")) {
			return Job{}, errIdentity
		}
		locs := []string{}
		modes := []string{}
		for _, v := range array(a["PositionLocation"]) {
			if obj(v) == nil {
				return Job{}, errSchema
			}
			l := first(field(v, "DisplayName"), strings.Join(unique(field(v, "CityName"), field(v, "CountryName")), ", "))
			locs = append(locs, l)
			if matches(`\b(remote|hybrid|telecommute)\b`, l) {
				modes = append(modes, l)
			}
		}
		src := "beesite:" + host(t.EndpointURL)
		locs = unique(locs...)
		j := t.job(src, src+":"+id, field(a, "PositionTitle"), strings.Join(locs, " | "), link)
		j.Offices = locs
		j.Updated = field(a, "PublicationStartDate")
		j.Raw = Object{"platform": "beesite", "endpoint_variant": t.EndpointVariant, "external_job_id": id, "position_id": field(a, "PositionID"), "organization": org, "parent_organization": parent, "work_modes": modes}
		return j, nil
	})
}
func ukg(s *scan) error {
	t := s.Target
	base := strings.TrimRight(t.CareersURL, "/")
	u, e := url.Parse(base)
	if e != nil || !HTTPS(base) || !matches(`^recruiting[0-9]*\.ultipro\.(ca|com)$`, host(base)) || u.RawQuery != "" || u.Fragment != "" || t.IdentityRegex == "" {
		return errIdentity
	}
	parts := strings.Split(u.Path, "/")
	if len(parts) != 4 || parts[2] != "JobBoard" || !matches(uuidPattern, parts[3]) {
		return errIdentity
	}
	r, e := s.get(base, nil)
	if e != nil {
		return e
	}
	board := embedded(r.body, "jobBoard:")
	name := field(board, "Name")
	if fold(field(board, "Id")) != fold(parts[3]) || !matches(t.IdentityRegex, name) || board["HasThirdPartyPostings"] != false || field(board, "OpportunityDetailUrl") != "" {
		return errIdentity
	}
	src := "ukg_pro:" + host(base) + ":" + fold(parts[1]) + ":" + fold(parts[3])
	for off := 0; ; {
		top := 50
		if off == 0 {
			top = min(t.MaxJobs, 50)
		} else {
			top = min(top, *s.Total-off)
		}
		p := Object{"opportunitySearch": Object{"Top": top, "Skip": off, "QueryString": "", "OrderBy": []Object{{"Value": "postedDateDesc", "PropertyName": "PostedDate", "Ascending": false}}, "Filters": []string{}}}
		m, e := s.send(base+"/JobBoardView/LoadSearchResults", p)
		if e != nil {
			return e
		}
		if e = s.total(integer(m["totalCount"])); e != nil {
			return e
		}
		rows := array(m["opportunities"])
		if rows == nil || len(rows) > top || off+len(rows) > *s.Total {
			return errSchema
		}
		for _, v := range rows {
			a := obj(v)
			id := field(a, "Id")
			if !matches(uuidPattern, id) || field(a, "Title") == "" {
				return errRecord
			}
			if !t.attributed(strings.Join([]string{field(a, "Title"), field(a, "BriefDescription"), field(a, "JobCategoryName"), field(a, "RequisitionNumber")}, " ")) {
				continue
			}
			locs := []string{}
			for _, l := range array(a["Locations"]) {
				address := strings.Join(unique(field(l, "Address.City"), field(l, "Address.State.Name", "Address.State.Code"), field(l, "Address.Country.Name", "Address.Country.Code")), ", ")
				var choices []string
				for _, k := range []string{"Name", "LocationId", "Address", "Description"} {
					if obj(l)["Display"+k] == true {
						if k == "Address" {
							choices = append(choices, address)
						} else {
							choices = append(choices, field(l, "Localized"+k))
						}
					}
				}
				locs = append(locs, first(append(choices, field(l, "LocalizedName"), field(l, "LocalizedLocationId"), address)...))
			}
			locs = unique(locs...)
			j := t.job(src, id, field(a, "Title"), strings.Join(locs, " | "), base+"/OpportunityDetail?opportunityId="+id)
			j.Offices = locs
			j.Departments = unique(field(a, "JobCategoryName"))
			j.Updated = dateOnly(field(a, "PostedDate"))
			j.Description = field(a, "BriefDescription")
			j.Raw = Object{"platform": "ukg_pro", "board_name": name, "requisition_number": a["RequisitionNumber"], "full_time": a["FullTime"], "job_location_type": a["JobLocationType"]}
			if e = s.add(j); e != nil {
				return e
			}
		}
		off += len(rows)
		if off == *s.Total {
			s.Accounted = ptr(off)
			s.verified()
			return nil
		}
		if len(rows) < top {
			return errConflict
		}
	}
}
func mcloud(s *scan) error {
	t := s.Target
	h := host(t.EndpointURL)
	size := t.PageSize
	if size == 10 {
		size = 20
	}
	if t.EndpointVariant != "google_jobs_v1" || size > 20 || !allowed(t.EndpointURL, t.AllowedSourceHosts...) || t.JobAttributionRegex == "" {
		return errIdentity
	}
	r, e := s.get(t.CareersURL, nil)
	if e != nil {
		return e
	}
	var cfg Object
	if !matches(t.IdentityRegex, r.body) || !decode(capture(`(?s)var\s+cws_opts\s*=\s*(\{.*?\});`, r.body), &cfg) || cfg["org"] != t.OrganizationID || host(field(cfg, "api")) != h || cfg["job_detail_path"] != "/job" {
		return errIdentity
	}
	ats := obj(cfg["ATS_params"])
	if raw := field(cfg, "ATS_params"); raw != "" {
		if json.Unmarshal([]byte(raw), &ats) != nil {
			return errSchema
		}
	}
	sites := labels(ats["CONFIG"], "ATS_HOST_NAME")
	for off := 0; ; {
		m, e := s.fetch(t.EndpointURL, Object{"companyName": t.OrganizationID, "pageSize": size, "offset": off, "orderBy": "posting_publish_time desc"})
		if e != nil {
			return e
		}
		if e = s.total(integer(m["totalHits"])); e != nil {
			return e
		}
		rows := array(m["searchResults"])
		if rows == nil || len(rows) > size || off+len(rows) > *s.Total {
			return errSchema
		}
		for _, v := range rows {
			a := obj(obj(v)["job"])
			id := field(a, "id")
			link := field(a, "url")
			if !matches(`^\d+$`, id) || !t.attributed(field(a, "company_name")+" | "+field(a, "brand")) || !HTTPS(link) || strings.Contains(link, "#") {
				return errIdentity
			}
			u, _ := url.Parse(link)
			if !t.apply(link) {
				ref := field(a, "ref", "clientid")
				if ref == "" || !allowed(link, sites...) || !matches(`(?:^|[/=?&_-])`+regexp.QuoteMeta(ref)+`(?:$|[/&?_-])`, link) {
					return errIdentity
				}
				link = absolute(t.CareersURL, "/job/"+id)
				if !t.apply(link) {
					return errIdentity
				}
			} else if !matches("^/job/"+id+"(?:/|$)", u.Path) {
				return errIdentity
			}
			locs := []string{strings.Join(unique(field(a, "primary_city"), field(a, "primary_state"), field(a, "primary_country")), ", ")}
			for _, l := range array(a["addtnl_locations"]) {
				locs = append(locs, city(l))
			}
			locs = unique(locs...)
			src := "mcloud_cws:" + h
			j := t.job(src+":"+t.OrganizationID, src+":"+id, field(a, "title"), strings.Join(locs, " | "), link)
			j.Offices = locs
			j.Updated = field(a, "open_date")
			for _, dep := range unique(field(a, "primary_category"), field(a, "parent_category"), field(a, "department")) {
				if fold(dep) != "na" {
					j.Departments = append(j.Departments, dep)
				}
			}
			j.Raw = Object{"platform": "mcloud_cws", "endpoint_variant": t.EndpointVariant, "organization_id": t.OrganizationID, "external_job_id": id, "reference": field(a, "ref"), "company_name": field(a, "company_name"), "brand": field(a, "brand"), "source_job_url": field(a, "url")}
			if e = s.add(j); e != nil {
				return e
			}
		}
		off += len(rows)
		if off == *s.Total {
			s.verified()
			return nil
		}
		if len(rows) == 0 {
			return errConflict
		}
	}
}
