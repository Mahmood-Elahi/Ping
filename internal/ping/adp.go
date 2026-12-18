package ping

import (
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
)

const adpAPI = "/mascsr/default/careercenter/public/events/staffing/v1/"
const myJobsAPI = "https://my.adp.com/myadp_prefix/mycareer/public/staffing/v1/job-requisitions/apply-custom-filters"
const myJobs = "https://myjobs.adp.com"
const adpID = `^[a-z0-9][a-z0-9:_-]{0,127}$`

func (s *scan) jsonGet(link string, params Object, h map[string]string, listing bool) (Object, error) {
	r, e := s.request("GET", query(link, params), nil, h, listing)
	if e != nil {
		return nil, e
	}
	return r.object()
}

// Only stable totals can extend the normal budget. Detail-coupled protocols
// can extend by ten listing requests, never to the listing-only ceiling.
func (t Target) limits(total, size, pages, observed int, cheap bool) (int, int) {
	if total >= observed && total <= 20000 && size > 0 {
		needed := pages + (total-observed+size-1)/size
		if needed <= 1000 && (cheap || needed <= t.MaxPages+10) {
			return max(t.MaxPages, needed), max(t.MaxJobs, total)
		}
	}
	return t.MaxPages, t.MaxJobs
}
func adp(s *scan) error {
	t := s.Target
	h := host(t.CareersURL)
	if t.MaxPages > 5 || t.MaxJobs > 100 || t.ProtocolRequestBudget > 2500 || t.IdentityRegex == "" || len(t.AllowedApplyHosts) != 1 || !t.apply(t.CareersURL) {
		return errIdentity
	}
	workforce := t.EndpointVariant == "workforce_now_requisitions_v1"
	headers := map[string]string{"Accept": "application/json", "User-Agent": "job-radar/1.0 (read-only public careers scan)"}
	base := "https://" + h
	common := Object{}
	source := "adp:" + fold(t.OrganizationID)
	idField := "reqId"
	if workforce {
		u, _ := url.Parse(t.CareersURL)
		q := u.Query()
		lang, cid, cc := q.Get("lang"), q.Get("cid"), q.Get("ccId")
		if !contains(h, "workforcenow.adp.com", "workforcenow.cloud.adp.com") || u.Path != "/mascsr/default/mdf/recruitment/recruitment.html" || u.Fragment != "" || len(q) != 3 || len(q["cid"])+len(q["ccId"])+len(q["lang"]) != 3 || !matches(`^[a-f0-9-]{36}$`, cid) || !matches(adpID, cc) || !contains(lang, "en_US", "en_CA") || t.EndpointURL != base+adpAPI+"job-requisitions" || t.PageSize != 10 {
			return errIdentity
		}
		common = Object{"cid": cid, "ccId": cc, "lang": lang, "locale": lang}
		maps.Copy(headers, map[string]string{"Accept-Language": lang, "Content-Type": "application/json", "X-Requested-With": "XMLHttpRequest", "locale": lang, "x-forwarded-host": h})
		m, e := s.jsonGet(base+adpAPI+"content-links/career-center", common, headers, false)
		if e != nil {
			return e
		}
		if len(array(m["contentLinks"])) == 0 || !matches(t.IdentityRegex, compact(m)) {
			return errIdentity
		}
		source = "adp:" + h + ":" + fold(cid)
		idField = "itemID"
	} else {
		if t.EndpointVariant != "myjobs_requisitions_v1" || t.EndpointURL != myJobsAPI || strings.TrimSuffix(t.CareersURL, "/") != myJobs+"/"+t.Slug+"/cx" || !re(`^[a-z0-9][a-z0-9-]{0,62}$`).MatchString(t.Slug) || !matches(adpID, t.OrganizationID) || t.PageSize > 20 {
			return errIdentity
		}
		headers["Referer"] = myJobs + "/"
		m, e := s.jsonGet(myJobs+"/public/staffing/v1/career-site/"+t.Slug, nil, headers, false)
		if e != nil {
			return e
		}
		if m["domain"] != t.Slug || m["orgoid"] != t.OrganizationID || m["active"] != true || !matches("^(?:"+t.IdentityRegex+")$", field(m, "clientName")) || field(m, "settings.careerSiteType") != "External" || len(field(m, "myJobsToken")) < 20 {
			return errIdentity
		}
		headers["Origin"] = myJobs
		headers["orgoid"] = t.OrganizationID
		headers["myjobstoken"] = field(m, "myJobsToken")
	}
	s.verified()
	seen := map[string]bool{}
	for offset := 0; ; offset += t.PageSize {
		p := maps.Clone(common)
		p["$top"] = t.PageSize
		p["$skip"] = offset
		if workforce {
			p["userQuery"] = ""
		} else {
			p["tz"] = "UTC"
			p["$orderby"] = "postingDate desc"
			p["$select"] = "reqId,jobTitle,publishedJobTitle,type,jobDescription,jobQualifications,workLevelCode,clientRequisitionID,postingDate,requisitionLocations,easyApplyEnabled,careerSiteDomains,canApply"
		}
		m, e := s.jsonGet(t.EndpointURL, p, headers, true)
		if e != nil {
			return e
		}
		rows := array(m["jobRequisitions"])
		n := integer(m["count"])
		if workforce {
			n = integer(at(m, "meta.totalNumber"))
			if len(m) == 1 && offset == 0 && len(rows) == 0 {
				n = 0
			} else if integer(at(m, "meta.startSequence")) != offset {
				return errSchema
			}
		}
		if rows == nil || n < 0 || len(rows) != min(t.PageSize, n-offset) {
			return errSchema
		}
		if e = s.total(n); e != nil {
			return e
		}
		end := offset + len(rows)
		if end == n {
			if e = atomicCheck(m, n); e != nil {
				return e
			}
		}
		// Admit the entire window before spending a single detail request.
		for _, v := range rows {
			id := field(v, idField)
			if !matches(adpID, id) {
				return errRecord
			}
			if seen[id] {
				return errMutation
			}
			seen[id] = true
		}
		pages, limit := t.limits(n, t.PageSize, 1+offset/t.PageSize, end, !workforce)
		for i, v := range rows {
			if offset+i >= limit {
				return errLimit
			}
			row := obj(v)
			id := field(v, idField)
			key := source + ":" + id
			locations, e := adpLocations(row["requisitionLocations"])
			if e != nil {
				return e
			}
			title, posted, description := field(row, "publishedJobTitle", "jobTitle"), field(row, "postingDate"), field(row, "jobDescription")
			jobSource, link := source+":"+t.Slug, strings.TrimSuffix(t.CareersURL, "/")+"/job-details?reqId="+url.QueryEscape(id)
			raw := Object{"platform": "adp", "endpoint_variant": t.EndpointVariant}
			if workforce {
				api := t.EndpointURL + "/" + id
				d, e := s.jsonGet(api, common, headers, false)
				if e == errTransient || e == errLimit {
					s.unreadable(source, key, e)
					if e == errLimit || s.HTTPStatus == 429 || s.RetryAt.After(s.clock()) {
						return errUnproven
					}
					continue
				}
				if e != nil {
					return e
				}
				ext := adpExternal(row)
				title, posted, description = field(row, "requisitionTitle"), field(row, "postDate"), field(d, "requisitionDescription")
				other, e := adpLocations(d["requisitionLocations"])
				if e != nil || ext == "" || adpExternal(d) != ext || d["itemID"] != id || title == "" || field(d, "requisitionTitle") != title || !sameSet(locations, other) {
					return errIdentity
				}
				if len(locations) == 0 {
					if compact(row["requisitionLocations"]) != compact(d["requisitionLocations"]) {
						return errIdentity
					}
					s.unreadable(source, key, errRecord)
					continue
				}
				jobSource = source
				link = fmt.Sprintf("%s?cid=%s&ccId=%s&jobId=%s&lang=%s", strings.Split(t.CareersURL, "?")[0], common["cid"], url.QueryEscape(field(common, "ccId")), url.QueryEscape(ext), common["lang"])
				raw["item_id"] = id
				raw["external_job_id"] = ext
				raw["api_detail_url"] = api
			} else {
				domains := array(row["careerSiteDomains"])
				if len(domains) != 1 || domains[0] != t.Slug || row["canApply"] != true || len(locations) == 0 {
					return errRecord
				}
				raw["req_id"] = id
				raw["client_requisition_id"] = field(row, "clientRequisitionID")
			}
			raw["detail_url"] = link
			raw["apply_url"] = link
			raw["source_posted_at"] = null(posted)
			j := t.job(jobSource, key, title, strings.Join(locations, " | "), link)
			j.Raw = raw
			j.Offices = locations
			j.Description = clean(htmlText(description))
			j.Updated = dateOnly(posted)
			if posted != "" && j.Updated == "" {
				return errRecord
			}
			if e = s.hydrated(j); e != nil {
				return e
			}
		}
		if end == n {
			return nil
		}
		if end >= limit || offset/t.PageSize+1 >= pages {
			return errLimit
		}
	}
}
func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for _, k := range a {
		if !slices.Contains(b, k) {
			return false
		}
	}
	return true
}
func adpExternal(v Object) string {
	var id string
	for _, r := range array(at(v, "customFieldGroup.stringFields")) {
		if field(r, "nameCode.codeValue") == "ExternalJobID" {
			if id != "" || !matches(adpID, field(r, "stringValue")) {
				return ""
			}
			id = field(r, "stringValue")
		}
	}
	return id
}
func adpLocations(v any) ([]string, error) {
	var out []string
	if v != nil && array(v) == nil {
		return nil, errRecord
	}
	for _, x := range array(v) {
		m := obj(x)
		if m == nil || m["nameCode"] != nil && obj(m["nameCode"]) == nil {
			return nil, errRecord
		}
		value := field(m, "nameCode.longName", "nameCode.shortName", "formattedAddress", "displayName", "locationName")
		for _, a := range []any{m, m["workLocation"]} {
			if value != "" || a == nil {
				break
			}
			if obj(a) == nil {
				return nil, errRecord
			}
			if value = field(a, "formattedAddress", "displayName", "locationName", "name"); value != "" {
				break
			}
			if obj(a)["address"] != nil {
				a = at(a, "address")
				if obj(a) == nil {
					return nil, errRecord
				}
			}
			parts := unique(field(a, "addressLineOne", "addressLine1", "lineOne"))
			for i, keys := range [][]string{{"cityName", "city"}, {"countrySubdivisionLevel1", "stateProvince", "stateCode", "state"}, {"postalCode", "zipCode"}, {"country", "countryCode", "isoCountryCode"}} {
				for _, k := range keys {
					if at(a, k) == nil {
						continue
					}
					name, e := adpGeo(at(a, k), i, 0)
					if e != nil {
						return nil, e
					}
					if name != "" {
						if i == 2 && len(parts) > 0 {
							parts[len(parts)-1] += " " + name
						} else {
							parts = append(parts, name)
						}
						break
					}
				}
			}
			value = strings.Join(parts, ", ")
		}
		out = append(out, value)
	}
	return unique(out...), nil
}
func adpGeo(v any, component, depth int) (string, error) {
	if v == nil {
		return "", nil
	}
	if value, ok := v.(string); ok {
		value = clean(value)
		if len(value) > 200 || matches(`^[\[{]|[}\]]$|^([+-]?\d+(\.\d+)?|(loc(ation)?|id|code)[-_ ]?\d{2,}|[a-f0-9-]{36})$`, value) {
			return "", nil
		}
		return value, nil
	}
	if depth >= 5 {
		return "", errRecord
	}
	if a := array(v); a != nil {
		if len(a) > 8 {
			return "", errRecord
		}
		var out string
		for _, x := range a {
			val, e := adpGeo(x, component, depth+1)
			if e != nil || out != "" && val != "" && !strings.EqualFold(val, out) {
				return "", errRecord
			}
			out = first(out, val)
		}
		return out, nil
	}
	if obj(v) == nil {
		return "", errRecord
	}
	for _, k := range []string{"longName", "shortName", "name", "displayValue", "value", "nameCode", "codeValue", "code", "isoCode"} {
		if at(v, k) == nil {
			continue
		}
		val, e := adpGeo(at(v, k), component, depth+1)
		if e != nil {
			return "", e
		}
		if contains(k, "codeValue", "code", "isoCode") && (component == 0 || component == 1 && !matches(`^[a-z]{2,3}(-[a-z0-9]{1,3})?$`, val) || component == 2 && (!matches(`^[a-z0-9 -]{3,12}$`, val) || !matches(`\d`, val)) || component == 3 && !matches(`^[a-z]{2,3}$`, val)) {
			continue
		}
		if val != "" {
			return val, nil
		}
	}
	return "", nil
}
