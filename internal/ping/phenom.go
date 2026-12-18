package ping

import (
	"encoding/json"
	"maps"
	"net/url"
	"strings"
	"time"
)

type phenomBoard struct {
	domain, ref, tenant, site, marker string
	employers                         []string
}

var linkedBoards = map[string]phenomBoard{
	"OMERS":             {"omers.com", "OMEOMECA", "omers", "OMERS_External", "omersOrOxford", []string{"OMERS", "Oxford Properties"}},
	"Bird Construction": {"bird.ca", "BIRBCGCA", "bird", "BirdConstructionCareers", "companyName", []string{"Bird Construction Inc."}},
}

func phenom(s *scan) error {
	t := s.Target
	linked := t.EndpointVariant == "workday_linked_discovery"
	if !linked && t.EndpointVariant != "embedded_refine_search" || !matches(`^[A-Z0-9][A-Z0-9_-]{1,63}$`, t.RefNum) || !matches(`^[a-z]{2,8}_[a-z]{2,12}$`, t.Locale) || !HTTPS(t.CareersURL) || !allowed(t.SearchURL, host(t.CareersURL)) || !matches(`/search-results/?$`, t.SearchURL) || t.MaxPages > 50 || len(t.AllowedApplyHosts) == 0 {
		return errIdentity
	}
	if t.ApplyURLTemplate != "" && (strings.Count(t.ApplyURLTemplate, "{job_seq_no}") != 1 || !allowed(t.ApplyURLTemplate, host(t.CareersURL))) {
		return errIdentity
	}
	b := linkedBoards[t.Name]
	if linked && (b.ref == "" || t.InventoryAuthority != "discovery_only" || t.SourceScope != "default" || t.Locale != "en_ca" || t.CareersURL != "https://careers."+b.domain+"/ca/en" || t.SearchURL != t.CareersURL+"/search-results" || t.RefNum != b.ref || t.SiteID != b.site || t.Tenant != b.tenant || !sameSet(t.AllowedApplyHosts, []string{b.tenant + ".wd3.myworkdayjobs.com"}) || t.ApplyURLTemplate != "" || t.MaxResponseBytes > 3000000) {
		return errIdentity
	}
	var expected map[string]int
	observed := map[string]int{}
	seen := map[string]bool{}
	for off := 0; ; off += 10 {
		if linked && (off >= min(t.MaxJobs, 10*t.MaxPages)) {
			return errLimit
		}
		var params Object
		if off > 0 {
			if e := s.wait(s.ctx, 200*time.Millisecond); e != nil {
				return e
			}
			params = Object{"from": off, "s": 1}
		}
		r, e := s.get(t.SearchURL, params)
		if e != nil {
			return e
		}
		if !hasType(r, "html") {
			return errSchema
		}
		var config Object
		if !decode(capture(`(?s)var\s+phApp\s*=\s*phApp\s*\|\|\s*(\{.*?\})\s*;\s*phApp\.ddo\s*=`, r.body), &config) {
			return errSchema
		}
		if fold(field(config, "refNum")) != fold(t.RefNum) || fold(field(config, "locale")) != fold(t.Locale) || fold(field(config, "siteType")) != "external" || fold(field(config, "pageName")) != "search-results" || !allowed(field(config, "baseDomain"), host(t.SearchURL)) {
			return errIdentity
		}
		if linked || strings.Contains(r.body, "phApp.sessionParams =") {
			if embedded(r.body, "phApp.sessionParams =")["from"] != str(off) {
				return errConflict
			}
		}
		search := obj(embedded(r.body, "phApp.ddo =")["eagerLoadRefineSearch"])
		rows, n := array(at(search, "data.jobs")), integer(search["totalHits"])
		if rows == nil || integer(search["status"]) != 200 || integer(search["hits"]) != len(rows) || len(rows) != min(10, n-off) {
			return errSchema
		}
		if e = s.total(n); e != nil {
			return e
		}
		if linked {
			groups, e := b.observe(config, search, rows, n, observed)
			if e != nil {
				return e
			}
			if expected != nil && !maps.Equal(expected, groups) {
				return errConflict
			}
			expected = groups
			if off+len(rows) == n && !maps.Equal(expected, observed) {
				return errConflict
			}
		}
		s.verified()
		for _, x := range rows {
			if linked && len(s.Jobs) >= t.MaxJobs {
				return errLimit
			}
			j, e := t.phenomJob(obj(x))
			if e != nil {
				if linked {
					return e
				}
				s.Rejected++
				continue
			}
			if seen[j.ID] {
				if linked {
					return errConflict
				}
				return errMutation
			}
			seen[j.ID] = true
			if e = s.add(j); e != nil {
				return e
			}
		}
		if len(rows) > 0 && len(s.Jobs) == 0 {
			return errRecord
		}
		if off+len(rows) == n {
			return nil
		}
		if n > 20000 && off/10+1 >= t.MaxPages {
			return errLimit
		}
	}
}

// These two sites expose Workday links. Check unfiltered search scope, row
// visibility and the complete grouping, without granting CXS ownership.
func (b phenomBoard) observe(config, search Object, rows []any, total int, observed map[string]int) (map[string]int, error) {
	data := obj(search["data"])
	if config["baseUrl"] != "https://careers."+b.domain+"/ca/en/" || config["baseDomain"] != "https://careers."+b.domain || config["refNum"] != b.ref || config["locale"] != "en_ca" || at(search, "eid.searchType") != "allJobs" || at(search, "eid.query") != "" || data["keywords"] != "" || field(data, "subsearch") != "" || len(array(data["ui_skills_selection"])) != 0 || len(rows) == 0 {
		return nil, errIdentity
	}
	for _, k := range []string{"placeVal", "place_id", "latitude", "longitude"} {
		if at(data, "locationData."+k) != "" {
			return nil, errIdentity
		}
	}
	group, prop := "positionType", "positionType"
	if b.tenant == "omers" {
		group, prop = "businessGroup", "omersOrOxford"
	}
	sum := 0
	var groups map[string]int
	for _, f := range array(data["aggregations"]) {
		if obj(f) == nil {
			return nil, errSchema
		}
		if field(f, "field") != group {
			continue
		}
		if groups != nil {
			return nil, errSchema
		}
		groups = map[string]int{}
		for label, x := range obj(at(f, "value")) {
			n := integer(x)
			if label == "" || n < 1 || group == "businessGroup" && !contains(label, b.employers...) {
				return nil, errIdentity
			}
			groups[label] = n
			sum += n
		}
	}
	if sum != total {
		return nil, errConflict
	}
	prefix := "https://" + b.tenant + ".wd3.myworkdayjobs.com/" + b.site + "/job/"
	for _, x := range rows {
		req, link := field(x, "reqId"), field(x, "applyUrl")
		if !contains(field(x, b.marker), b.employers...) || field(x, "locale") != "en_CA" || field(x, "siteType") != "external" || compact(at(x, "jobVisibility")) != `["external"]` || field(x, "visibilityType") != "External" || !re(`^JR-\d+$`).MatchString(req) || field(x, "jobId") != req || !strings.HasPrefix(link, prefix) || !re(`^(?:[\w-]+/)?[\w-]+_`+req+`(?:-[0-9]+)?/apply$`).MatchString(strings.TrimPrefix(link, prefix)) {
			return nil, errIdentity
		}
		k := field(x, prop)
		observed[k]++
		if observed[k] > groups[k] {
			return nil, errConflict
		}
	}
	return groups, nil
}
func (t Target) phenomJob(m Object) (Job, error) {
	ref := field(m, "applyUrl")
	if ref == "" && field(m, "jobSeqNo") != "" {
		ref = strings.ReplaceAll(t.ApplyURLTemplate, "{job_seq_no}", url.PathEscape(field(m, "jobSeqNo")))
	}
	link := strings.SplitN(absolute(strings.TrimRight(t.CareersURL, "/")+"/", ref), "#", 2)[0]
	if !allowed(link, append([]string{host(t.CareersURL), host(t.SearchURL)}, t.AllowedApplyHosts...)...) {
		return Job{}, errIdentity
	}
	u, _ := url.Parse(link)
	id := first(field(m, "reqId", "jobId", "jobSeqNo"), u.Query().Get("career_job_req_id"), capture(`(?i)_([a-z0-9-]+)/(?:apply)?/?$`, u.Path))
	if id == "" || field(m, "title") == "" {
		return Job{}, errRecord
	}
	locations := []string{field(m, "location"), field(m, "locationName"), field(m, "cityStateCountry"), field(m, "cityState")}
	for _, k := range []string{"multi_location", "multi_location_array"} {
		for _, v := range array(m[k]) {
			locations = append(locations, first(str(v), field(v, "location", "cityStateCountry", "cityState")))
		}
	}
	locs := []string{}
	for _, v := range unique(locations...) {
		covered := false
		for _, old := range locs {
			if strings.Contains(fold(old), fold(v)) || strings.Contains(fold(v), fold(old)) {
				covered = true
				break
			}
		}
		if !covered {
			locs = append(locs, v)
		}
	}
	display := strings.Join(locs, " | ")
	for _, k := range []string{"remote", "workstyle", "workStyle", "workLocation"} {
		v := field(m, k)
		if matches("remote|hybrid", v) && !strings.Contains(fold(display), fold(v)) {
			display = strings.Join(unique(display, v), " | ")
		}
	}
	src := "phenom:" + host(t.SearchURL) + ":" + t.RefNum
	j := t.job(src, src+":"+id, clean(field(m, "title")), display, link)
	j.Offices = locs
	var groups []string
	for _, k := range strings.Fields("department departmentName category subCategory businessSegment businessUnit businessUnitCustom division team jobFamily") {
		groups = append(groups, field(m, k))
	}
	for _, v := range array(m["multi_category"]) {
		groups = append(groups, first(str(v), field(v, "category")))
	}
	j.Departments = unique(groups...)
	j.Description = htmlText(field(m, "description", "descriptionTeaser", "ml_job_parser.descriptionTeaser", "ml_job_parser.descriptionTeaser_ats", "ml_job_parser.descriptionTeaser_first200"))
	for _, k := range []string{"postedDate", "jobUpdatedDate", "jobUpdated", "dateCreated"} {
		if field(m, k) == "" {
			continue
		}
		if num, ok := m[k].(json.Number); ok {
			if sec, e := num.Float64(); e == nil && sec > -62135596800 && sec < 253402300800 {
				j.Updated = time.Unix(int64(sec), 0).UTC().Format(time.DateOnly)
			}
		} else {
			j.Updated = dateOnly(field(m, k))
		}
		break
	}
	j.Raw = Object{"platform": "phenom", "endpoint_variant": t.EndpointVariant, "ref_num": t.RefNum, "locale": t.Locale, "endpoint_url": t.SearchURL, "external_job_id": id, "job": m}
	return j, nil
}
