package ping

import (
	"html"
	"strings"
)

const dfOrigin = "https://jobs.dayforcehcm.com"

func (t Target) dfRoot() string { return dfOrigin + "/" + t.Locale + "/" + t.Tenant + "/" + t.SiteID }
func hasType(r response, kind string) bool {
	ct := r.header.Get("Content-Type")
	return ct == "" || strings.Contains(fold(ct), kind)
}
func dfText(v string) string { return clean(html.UnescapeString(v)) }
func dayforce(s *scan) error {
	t := s.Target
	if t.EndpointVariant != "nextjs_jobposting_search" || !matches(`^[a-z0-9][a-z0-9_-]{0,62}$`, t.Tenant) || !matches(`^[a-z0-9][a-z0-9_-]{0,62}$`, t.SiteID) || !re(`^[a-z]{2}-[A-Z]{2}$`).MatchString(t.Locale) || !strings.EqualFold(strings.TrimSuffix(t.SearchURL, "/"), t.dfRoot()) || !strings.EqualFold(t.EndpointURL, dfOrigin+"/api/geo/"+t.Tenant+"/jobposting/search") || len(t.AllowedApplyHosts) != 1 || !t.apply(t.SearchURL) || t.PageSize != 25 || t.MaxPages > 5 || t.MaxJobs > 25*t.MaxPages || t.MaxResponseBytes > 3000000 || s.budget > 5000 {
		return errIdentity
	}
	r, e := s.detail(t.SearchURL)
	if e != nil {
		return e
	}
	if !hasType(r, "html") || len(r.body) > 1000000 {
		return errSchema
	}
	shell := script(document(r.body), "script#__NEXT_DATA__")
	tenant, board := fold(t.Tenant), fold(t.SiteID)
	if fold(field(shell, "query.clientNamespace")) != tenant || fold(field(shell, "query.careerSiteXRefCode")) != board {
		return errIdentity
	}
	var site Object
	for _, q := range array(at(shell, "props.pageProps.dehydratedState.queries")) {
		if field(q, "queryKey.0") == "site-info" {
			if site != nil || obj(at(q, "state.data")) == nil {
				return errSchema
			}
			site = obj(at(q, "state.data"))
		}
	}
	bid := integer(site["jobBoardId"])
	if fold(field(site, "clientNamespace")) != tenant || fold(field(site, "jobBoardCode")) != board || site["cultureCode"] != t.Locale || bid <= 0 {
		return errIdentity
	}
	if proof := t.DayforceIdentity; len(proof) > 0 {
		link := proof["official_source_url"]
		if !HTTPS(link) || strings.HasSuffix(host(link), ".dayforcehcm.com") || fold(proof["expected_tenant"]) != tenant || fold(proof["expected_board"]) != board {
			return errIdentity
		}
		s.verified()
	}
	headers := map[string]string{"Accept": "application/json", "Referer": t.SearchURL, "User-Agent": "job-radar/1.0 (read-only public careers scan)"}
	r, e = s.request("GET", dfOrigin+"/api/auth/csrf", nil, headers, false)
	if e != nil {
		return e
	}
	csrf, e := r.object()
	token := field(csrf, "csrfToken")
	if e != nil || len(r.body) > 10000 || !matches(`^[a-z0-9._~-]{32,256}$`, token) {
		return errSchema
	}
	headers["X-CSRF-TOKEN"] = token
	headers["Origin"] = dfOrigin
	source := "dayforce:" + tenant + ":" + board
	postings, reqs := map[int]bool{}, map[int]bool{}
	details := 0
	for off := 0; off < 25*t.MaxPages; off += 25 {
		p := Object{"clientNamespace": site["clientNamespace"], "jobBoardCode": site["jobBoardCode"], "cultureCode": t.Locale, "paginationStart": off}
		r, e = s.request("POST", t.EndpointURL, p, headers, true)
		if e != nil {
			return e
		}
		m, e := r.object()
		rows, n := array(m["jobPostings"]), integer(m["maxCount"])
		if e != nil || !hasType(r, "json") || integer(m["offset"]) != off || integer(m["count"]) != len(rows) || rows == nil || len(rows) > 25 || n < off+len(rows) {
			return errSchema
		}
		if e = s.total(n); e != nil {
			return e
		}
		if len(rows) == 0 && off < n {
			return errConflict
		}
		for _, x := range rows {
			row := obj(x)
			id, req := integer(row["jobPostingId"]), integer(row["jobReqId"])
			if id < 1 || req < 1 || field(row, "jobTitle") == "" {
				return errRecord
			}
			if postings[id] {
				return errLoop
			}
			postings[id] = true
			if fold(field(row, "clientNamespace")) != tenant || integer(row["jobBoardId"]) != bid {
				return errIdentity
			}
			// Different postings of one requisition count toward the raw total exactly once each.
			if reqs[req] {
				continue
			}
			reqs[req] = true
			if len(reqs) > t.MaxJobs {
				return errLimit
			}
			link := t.dfRoot() + "/jobs/" + str(id)
			key := source + ":" + str(req)
			virtual := row["hasVirtualLocation"] == true
			raw, locations, e := dfLocations(row, virtual)
			if e != nil {
				return e
			}
			if raw == nil {
				if details >= 10 {
					return errLimit
				}
				details++
				r, e := s.request("GET", link, nil, map[string]string{"Referer": t.SearchURL, "Accept": "text/html,application/xhtml+xml"}, false)
				if e == errTransient {
					s.unreadable(source, key, e)
					if r.status == 429 || r.header.Get("Retry-After") != "" {
						return errUnproven
					}
					continue
				}
				if e != nil {
					return e
				}
				if !hasType(r, "html") {
					return errSchema
				}
				d, e := dfDetail(script(document(r.body), "script#__NEXT_DATA__"), row)
				if e != nil {
					return e
				}
				raw, locations, e = dfLocations(d, false)
				if e != nil {
					return e
				}
				if len(raw) == 0 {
					s.unreadable(source, key, errRecord)
					continue
				}
			}
			j := t.job(source, key, dfText(field(row, "jobTitle")), strings.Join(locations, " | "), link)
			j.Offices = locations
			j.Description = dfText(field(row, "jobDescription"))
			if date := field(row, "postingStartTimestampUTC"); date != "" {
				j.Updated = dateOnly(date[:min(10, len(date))])
				if j.Updated == "" {
					return errRecord
				}
			}
			j.Raw = Object{"platform": "dayforce", "endpoint_variant": t.EndpointVariant, "job_posting_id": id, "requisition_id": req, "job_board_id": bid, "has_virtual_location": virtual, "posting_expiry": dfText(field(row, "postingExpiryTimestampUTC")), "posting_locations": raw, "detail_url": link, "apply_url": link}
			if e = s.hydrated(j); e != nil {
				return e
			}
		}
		s.Accounted = ptr(len(postings))
		if off+len(rows) == n {
			return atomicCheck(m, n)
		}
		if len(rows) < 25 {
			return errConflict
		}
		if len(reqs) >= t.MaxJobs {
			return errLimit
		}
	}
	return errLimit
}

var dfAddress = strings.Fields("formattedAddress address addressLineOne addressLine1 cityName city stateProvince stateName stateCode state countryName country countryCode isoCountryCode")
var dfAlternate = strings.Fields("primaryLocation jobLocation workLocation siteLocation locationDetails")
var dfNames = strings.Fields("primaryLocationName jobLocationName workLocationName locationName")
var dfLocKeys = append(append(append([]string{"postingLocations"}, dfAddress...), dfAlternate...), dfNames...)

func dfLocations(m Object, remote bool) ([]any, []string, error) {
	var rows []any
	var locs []string
	if remote {
		locs = append(locs, "Remote")
	}
	for _, k := range append([]string{"postingLocations"}, dfAlternate...) {
		v := m[k]
		if v == nil {
			if remote {
				return []any{}, locs, nil
			}
			continue
		}
		if obj(v) != nil {
			rows = []any{v}
		} else if rows = array(v); rows == nil {
			return nil, nil, errRecord
		}
		if len(rows) > 0 || k == "postingLocations" {
			break
		}
		rows = nil
	}
	if rows == nil {
		if name := field(m, dfNames...); name != "" {
			rows = []any{Object{"locationName": name}}
		} else {
			exp := Object{}
			for _, k := range dfAddress {
				if v, ok := m[k]; ok {
					exp[k] = v
				}
			}
			if len(exp) > 0 {
				rows = []any{exp}
			}
		}
	}
	for _, v := range rows {
		loc := field(v, "formattedAddress", "locationName", "displayName", "name")
		if loc == "" {
			a := obj(v)
			if a["address"] != nil {
				a = obj(a["address"])
			}
			parts := []string{}
			for _, keys := range [][]string{{"addressLineOne", "addressLine1", "lineOne"}, {"cityName", "city"}, {"stateProvince", "stateName", "stateCode", "state"}, {"countryName", "country", "countryCode", "isoCountryCode"}} {
				for _, k := range keys {
					x := a[k]
					val, ok := x.(string)
					if x != nil && !ok {
						if obj(x) == nil {
							return nil, nil, errRecord
						}
						val = field(x, "longName", "shortName", "name", "codeValue")
					}
					if clean(val) != "" {
						parts = append(parts, clean(val))
						break
					}
				}
			}
			loc = strings.Join(parts, ", ")
		}
		if dfText(loc) == "" {
			return nil, nil, errRecord
		}
		locs = append(locs, dfText(loc))
	}
	return rows, unique(locs...), nil
}

// Require unambiguous structured identity. Titles and location text alone
// cannot select a detail unless the Next route identifies this exact posting.
func dfDetail(data, listing Object) (Object, error) {
	if data == nil {
		return nil, errSchema
	}
	fields := [][]string{{"jobPostingId", "postingId", "postingID", "jobId"}, {"jobReqId", "requisitionId", "requisitionID", "reqId"}, {"referenceNumber", "requisitionNumber", "jobRequisitionNumber"}}
	want := [3]string{}
	for i, keys := range fields {
		want[i] = field(listing, keys...)
		if i == 2 {
			for _, k := range keys {
				if v, ok := listing[k]; ok && (str(v) != want[i] || str(v) == "") {
					return nil, errIdentity
				}
			}
		}
	}
	title := dfText(field(listing, "jobTitle"))
	route := false
	for _, k := range []string{"jobPostingId", "postingId", "jobId", "id"} {
		if val, ok := obj(data["query"])[k]; ok {
			if str(val) != want[0] {
				return nil, errIdentity
			}
			route = true
		}
	}
	var best Object
	strength, visited := 0, 0
	ambiguous := false
	var walk func(any, int) error
	walk = func(v any, depth int) error {
		visited++
		if depth > 24 || visited > 10000 {
			return errLimit
		}
		for _, item := range array(v) {
			if e := walk(item, depth+1); e != nil {
				return e
			}
		}
		m := obj(v)
		if m == nil {
			return nil
		}
		for _, item := range m {
			if e := walk(item, depth+1); e != nil {
				return e
			}
		}
		name := dfText(field(m, "jobTitle", "title"))
		count := 0
		for _, k := range dfLocKeys {
			if _, ok := m[k]; ok {
				count++
			}
		}
		if count == 0 && name == "" {
			return nil
		}
		ids := [3]string{}
		valid := true
		record := func(i int, x string) {
			if !matches(`^[a-z0-9._:-]{1,128}$`, x) || ids[i] != "" && ids[i] != x {
				valid = false
			}
			ids[i] = x
		}
		read := func(node Object) {
			for i, keys := range fields {
				for _, k := range keys {
					if x, ok := node[k]; ok {
						record(i, str(x))
					}
				}
			}
		}
		read(m)
		for _, key := range strings.Fields("canonicalUrl canonicalPostingUrl jobPostingUrl jobUrl applyUrl url") {
			if id := capture(`/jobs/([A-Za-z0-9._:-]+)(?:[/?#]|$)`, field(m, key)); id != "" {
				record(0, id)
			}
		}
		for _, key := range strings.Fields("identifier identifiers postingIdentifier requisitionIdentifier jobIdentifier") {
			x, ok := m[key]
			if !ok {
				continue
			}
			a := array(x)
			if a == nil {
				a = []any{x}
			}
			if len(a) > 16 {
				return errLimit
			}
			for _, objVal := range a {
				if obj(objVal) == nil {
					return errSchema
				}
				read(obj(objVal))
				kind := fold(field(objVal, "type", "name", "key", "identifierType"))
				if val := field(objVal, "value", "codeValue", "id"); val != "" {
					switch {
					case strings.Contains(kind, "post") || contains(kind, "jobid", "job id"):
						record(0, val)
					case strings.Contains(kind, "reference"):
						record(2, val)
					case strings.Contains(kind, "req"):
						record(1, val)
					}
				}
			}
		}
		if !valid {
			return errIdentity
		}
		score := 0
		for i, id := range ids {
			if id != "" {
				if id != want[i] {
					if name == "" || name == title {
						return errIdentity
					}
					return nil
				}
				score++
			}
		}
		if score > 0 {
			score += 50
			if count > 0 {
				score += 5
			}
		} else if route && count > 0 && (name == "" || name == title) {
			score = count
			if name != "" {
				score += 2
			}
		} else {
			return nil
		}
		if score > strength {
			strength = score
			best = m
			ambiguous = false
		} else if score == strength && compact(m) != compact(best) {
			ambiguous = true
		}
		return nil
	}
	if e := walk(data, 0); e != nil {
		return nil, e
	}
	if ambiguous || best == nil || best["clientNamespace"] != nil && !strings.EqualFold(field(best, "clientNamespace"), field(listing, "clientNamespace")) || best["jobBoardId"] != nil && integer(best["jobBoardId"]) != integer(listing["jobBoardId"]) || field(best, "jobTitle") != "" && dfText(field(best, "jobTitle")) != title {
		return nil, errIdentity
	}
	return best, nil
}
