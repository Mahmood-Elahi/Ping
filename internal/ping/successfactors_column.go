package ping

import (
	"html"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

func sfPrimary(row Object) ([]string, error) {
	val := row["primLocation"]
	if val == nil {
		return nil, nil
	}
	raw, ok := val.(string)
	if !ok {
		return nil, errSchema
	}
	name := clean(htmlText(raw))
	if name == "" || utf8.RuneCountInString(name) > 240 || matches(`^[a-z][a-z0-9+.-]*://|^[\[{]|[\]}]$`, name) {
		return nil, nil
	}
	parts := unique(strings.Split(name, ",")...)
	for _, part := range parts {
		if !matches(`\pL`, part) || matches(`[^\pL\pN .’'()/&-]`, part) {
			return nil, nil
		}
	}
	if len(parts) > 1 || rmkLocations[fold(name)] {
		return []string{name}, nil
	}
	if re(`^[A-Z0-9_-]{2,32}$`).MatchString(name) {
		return nil, nil
	}
	words := re(`\pL+`)
	region, _ := row["region"].(string)
	region = clean(htmlText(region))
	if utf8.RuneCountInString(region) <= 80 && !strings.ContainsAny(region, ",{}[]:=") && (rmkLocations[fold(region)] || len(words.FindAllString(region, 2)) == 2) {
		return []string{name + ", " + region}, nil
	}
	if len(words.FindAllString(name, 2)) == 2 {
		return []string{name}, nil
	}
	return nil, nil
}
func sfLocations(row Object) ([]string, error) {
	for _, key := range []string{"jobLocationShort", "jobLocation", "location"} {
		if row[key] == nil {
			continue
		}
		entries := array(row[key])
		if entries == nil {
			return nil, errSchema
		}
		var values []string
		for _, v := range entries {
			if m := obj(v); m != nil {
				v = m["value"]
				if v == nil {
					continue
				}
			}
			raw, ok := v.(string)
			if !ok {
				return nil, errSchema
			}
			values = append(values, htmlText(raw))
		}
		if locs := unique(values...); len(locs) > 0 {
			return locs, nil
		}
	}
	return sfPrimary(row)
}

func (t Target) sfDetail(j *Job, id string, r response) error {
	if !hasType(r, "html") || !matches(t.IdentityRegex, r.body) {
		return errIdentity
	}
	doc := document(r.body)
	canonical := selectAll(doc, `link[rel="canonical"]`)
	titles := selectAll(doc, `meta[property="og:title"]`)
	apply := re(`j2w\.Apply\.init\s*\(\s*\{[^}]*jobID\s*:\s*([0-9]+)`).FindAllStringSubmatch(r.body, -1)
	if len(canonical) != 1 || len(titles) != 1 || clean(attr(titles[0], "content")) != j.Title || len(apply) != 1 || apply[0][1] != id {
		return errIdentity
	}
	u, e := url.Parse(absolute(j.URL, attr(canonical[0], "href")))
	if e != nil || !HTTPS(u.String()) || u.Host != host(t.SearchURL) || !strings.HasSuffix(strings.TrimRight(u.Path, "/"), "/"+id+"-"+t.Locale) {
		return errIdentity
	}
	fields := map[string][]string{}
	var req []string
	for _, item := range selectAll(doc, "li") {
		m := re(`^([A-Za-z#%][A-Za-z0-9 #&/%-]{1,40}):\s*(.+)$`).FindStringSubmatch(visible(item))
		if len(m) == 0 {
			continue
		}
		k := fold(m[1])
		fields[k] = append(fields[k], m[2])
		if contains(k, "req id", "requisition id") && matches(`^\d{1,18}$`, m[2]) {
			req = append(req, m[2])
		}
	}
	if len(req) == 0 {
		for _, m := range re(`(?i)\bRequisition\s+ID:\s*([0-9]{1,18})\b`).FindAllStringSubmatch(visible(doc), -1) {
			req = append(req, m[1])
		}
	}
	for _, v := range req {
		if v != id {
			return errIdentity
		}
	}
	if len(j.Offices) == 0 {
		for _, n := range selectAll(doc, "meta[itemprop]") {
			if !slices.Contains(strings.Fields(fold(attr(n, "itemprop"))), "joblocation") {
				continue
			}
			v := clean(htmlText(attr(n, "content")))
			if v == "" {
				return errRecord
			}
			j.Offices = append(j.Offices, v)
		}
		if len(j.Offices) == 0 {
			j.Offices = fields["location"]
		}
		j.Offices = unique(j.Offices...)
		j.Location = strings.Join(j.Offices, " | ")
	}
	if j.Location == "" {
		return errRecord
	}
	j.Departments = unique(fields["department"]...)
	if descriptions := selectAll(doc, `[itemprop="description"]`); len(descriptions) == 1 {
		j.Description = visible(descriptions[0])
	}
	delete(j.Raw, "listing")
	delete(j.Raw, "detail_enrichment")
	j.Raw["fields"] = fields
	return nil
}

func sfColumnized(s *scan) error {
	t := s.Target
	origin := "https://" + host(t.SearchURL)
	if t.EndpointURL != origin+"/services/recruiting/v1/jobs" || !re(`^[a-z]{2}_[A-Z]{2}$`).MatchString(t.Locale) || t.PageSize != 10 || t.MaxJobs > 500 || len(t.AllowedApplyHosts) != 1 || !t.apply(t.SearchURL) || t.IdentityRegex == "" {
		return errIdentity
	}
	r, e := s.detail(t.SearchURL)
	if e != nil {
		return e
	}
	if !hasType(r, "html") || !matches(t.IdentityRegex, r.body) || !strings.Contains(r.body, "BS3ColumnizedSearch") || !strings.Contains(r.body, "j2w.searchManager") {
		return errIdentity
	}
	var token string
	for _, m := range re(`var\s+CSRFToken\s*=\s*"([^"]+)"`).FindAllStringSubmatch(r.body, -1) {
		if token != "" && token != m[1] {
			return errSchema
		}
		token = m[1]
	}
	if !matches(`^[0-9a-f-]{36}$`, token) {
		return errSchema
	}
	s.verified()
	headers := map[string]string{"Accept": "application/json", "Origin": origin, "Referer": t.SearchURL, "X-CSRF-Token": token}
	src := "sap_successfactors:" + host(t.SearchURL)
	seen := map[string]string{}
	defer func() {
		slices.SortFunc(s.Jobs, func(a, b Job) int {
			if a.Updated == b.Updated {
				return strings.Compare(b.ID, a.ID)
			}
			return strings.Compare(b.Updated, a.Updated)
		})
	}()
	for page := 1; page <= t.MaxPages; page++ {
		num := page
		if page == 1 {
			num = 0
		} else if e = s.wait(s.ctx, 200*time.Millisecond); e != nil {
			return e
		}
		body := Object{"keywords": "", "locale": t.Locale, "location": "", "pageNumber": num, "sortBy": "recent"}
		r, e = s.request("POST", t.EndpointURL, body, headers, true)
		if e != nil {
			return e
		}
		m, e := r.object()
		n := integer(m["totalJobs"])
		rows := array(m["jobSearchResult"])
		if e != nil || !hasType(r, "json") || n < 0 || rows == nil || len(rows) > 10 {
			return errSchema
		}
		if e = s.total(n); e != nil {
			return e
		}
		if len(seen)+len(rows) > n {
			return errConflict
		}
		var hints []Job
		if t.SelectiveDetailEnrichment {
			for _, v := range rows {
				row := obj(at(v, "response"))
				hints = append(hints, Job{Title: clean(field(row, "unifiedStandardTitle")), Raw: Object{"listing": row}})
			}
			if err := s.priorities(hints); err != nil {
				return err
			}
		}
		for i, v := range rows {
			row := obj(at(v, "response"))
			id := field(row, "id")
			if !matches(`^\d{1,18}$`, id) {
				return errRecord
			}
			if prior, ok := seen[id]; ok {
				if prior != compact(row) {
					return errRecord
				}
				return errMutation
			}
			seen[id] = compact(row)
			title := clean(field(row, "unifiedStandardTitle"))
			slug := html.UnescapeString(field(row, "unifiedUrlTitle"))
			part, err := url.PathUnescape(slug)
			if err != nil || title == "" || slug == "" || utf8.RuneCountInString(slug) > 240 || strings.ContainsAny(part, "/?#\\") || contains(part, ".", "..") || !slices.Contains(labels(row["supportedLocales"], ""), t.Locale) {
				return errIdentity
			}
			link := origin + "/job/" + strings.ReplaceAll(url.QueryEscape(part), "+", "%20") + "/" + id + "-" + t.Locale
			locs, err := sfLocations(row)
			if err != nil {
				return err
			}
			j := t.job(src, src+":"+id, title, strings.Join(locs, " | "), link)
			j.Offices = unique(locs...)
			j.Updated = sfDate(field(row, "unifiedStandardStart"))
			j.Raw = Object{"platform": t.Family(), "endpoint_variant": t.EndpointVariant, "external_job_id": id, "detail_url": link, "apply_url": link, "listing": row, "detail_enrichment": "not_requested"}
			if !t.SelectiveDetailEnrichment || hints[i].priority < 6 {
				detail, e := s.detail(link)
				if e == errTransient || e == errLimit {
					s.unreadable(src, j.ID, errTransient)
					if e == errLimit {
						return e
					}
					continue
				}
				if e != nil {
					return e
				}
				if e = t.sfDetail(&j, id, detail); e != nil {
					return e
				}
			}
			if e = s.hydrated(j); e != nil {
				return e
			}
			if len(s.Jobs) >= t.MaxJobs && len(seen) < n {
				return errLimit
			}
		}
		if len(seen) == n {
			return nil
		}
		if len(rows) < 10 {
			return errConflict
		}
	}
	return errLimit
}
