package ping

import (
	"encoding/json"
	"net/url"
	"strings"
	"time"
)

func official(t Target, base, ref string) string {
	link := strings.SplitN(absolute(base, ref), "#", 2)[0]
	link = strings.Replace(link, "http://", "https://", 1)
	if !HTTPS(link) {
		return ""
	}
	for _, h := range t.AllowedApplyHosts {
		if h != "" && (host(link) == fold(h) || strings.HasSuffix(host(link), "."+fold(h))) {
			return link
		}
	}
	return ""
}
func rejectedPage(doc *node) bool {
	return matches(`cloudflare challenge|access denied|request blocked|captcha|consent required|enable javascript to continue|javascript is required`, visible(doc)) || matches(`\b(session required|session expired|sign in|log in|login)\b`, text(doc, "title"))
}
func scalar(v any) string {
	if v == true {
		return "True"
	}
	if v == false {
		return "False"
	}
	return clean(str(v))
}
func jsonAt(v any, path string) any {
	if path == "" {
		return nil
	}
	if strings.Contains(path, "[") {
		path = re(`\[([0-9]+)\]`).ReplaceAllString(path, ".$1")
	}
	return at(v, path)
}
func itemsOf(v any) []any {
	if a := array(v); a != nil {
		return a
	}
	if v == nil {
		return nil
	}
	return []any{v}
}
func stringsFrom(v any, loc bool) []string {
	var out []string
	for _, x := range itemsOf(v) {
		m := obj(x)
		if m == nil {
			out = append(out, str(x))
			continue
		}
		if loc {
			parts := unique(field(m, "city"), field(m, "state"), field(m, "country"))
			if len(parts) > 0 {
				out = append(out, strings.Join(parts, ", "))
				continue
			}
		}
		for _, k := range []string{"name", "value", "label"} {
			if v, ok := m[k]; ok {
				out = append(out, stringsFrom(v, false)...)
				break
			}
		}
	}
	return unique(out...)
}
func jsonLDLocations(v any) []string {
	var out []string
	for _, x := range itemsOf(v) {
		if a := at(x, "address"); a != nil {
			x = a
		}
		if m := obj(x); m != nil {
			var parts []string
			for _, k := range []string{"addressLocality", "addressRegion", "addressCountry"} {
				parts = append(parts, stringsFrom(m[k], false)...)
			}
			out = append(out, strings.Join(parts, ", "))
		} else {
			out = append(out, stringsFrom(x, false)...)
		}
	}
	return unique(out...)
}
func (t Target) embeddedJob(m Object, base string) (Job, error) {
	value := func(key string) string {
		v := jsonAt(m, key)
		if v == nil && t.EndpointVariant == "next_data" {
			v = jsonAt(m, map[string]string{"label": "data.title", "link.url": "url", "link.id": "id"}[key])
		}
		return scalar(v)
	}
	title, id, href, updated, remote := value(t.TitleField), value(t.IDField), value(t.URLField), value(t.DateField), value(t.RemoteField)
	departments := stringsFrom(jsonAt(m, t.DepartmentField), false)
	var locs []string
	if t.EndpointVariant == "json_ld_job_posting" {
		title, id, href, updated, remote = value("title"), field(m, "identifier.value", "identifier"), value("url"), value("datePosted"), value("jobLocationType")
		locs = jsonLDLocations(m["jobLocation"])
		departments = stringsFrom(m["occupationalCategory"], false)
	} else if len(t.LocationFields) > 0 {
		for _, k := range t.LocationFields {
			locs = append(locs, stringsFrom(jsonAt(m, k), false)...)
		}
	} else {
		locs = stringsFrom(jsonAt(m, t.LocationField), true)
	}
	if t.ApplyURLTemplate != "" {
		ok := true
		href = re(`\{[a-zA-Z0-9_@.-]+\}`).ReplaceAllStringFunc(t.ApplyURLTemplate, func(x string) string {
			switch x {
			case "{id}":
				return id
			case "{value}":
				return href
			}
			key := x[1 : len(x)-1]
			if _, exists := m[key]; !exists {
				ok = false
			}
			return value(key)
		})
		if !ok || strings.ContainsAny(href, "{}") {
			return Job{}, errRecord
		}
	}
	link := official(t, base, href)
	if link == "" {
		return Job{}, errIdentity
	}
	if id == "" && t.ExternalIDRegex != "" {
		p := re(t.ExternalIDRegex)
		if p == nil {
			return Job{}, errSchema
		}
		if p.NumSubexp() == 0 {
			id = p.FindString(link)
		} else {
			id = capture(t.ExternalIDRegex, link)
		}
	}
	if id == "" && t.AllowURLIDFallback {
		u, _ := url.Parse(link)
		u.RawQuery = ""
		u.ForceQuery = false
		id = digest(u.String())[:24]
	}
	if id == "" || title == "" {
		return Job{}, errRecord
	}
	modes := []string{}
	for _, x := range append(locs, remote) {
		if matches(`\b(remote|hybrid|telecommute)\b`, x) {
			modes = append(modes, x)
		}
	}
	locs = unique(append(locs, remote)...)
	src := "embedded_data:" + host(t.ListingURL)
	j := t.job(src, src+":"+id, title, strings.Join(locs, " | "), link)
	j.Offices = locs
	j.Updated = updated
	j.Departments = departments
	j.Raw = Object{"platform": "javascript_embedded_data", "endpoint_variant": t.EndpointVariant, "external_job_id": id, "work_modes": modes, "source_posted_at": m["datePosted"]}
	return j, nil
}

func embeddedData(s *scan) error {
	t := s.Target
	direct := t.EndpointVariant == "public_json_endpoint"
	flight := t.EndpointVariant == "next_flight_collection"
	maxJobs := 20
	if flight {
		maxJobs = 1000
	}
	if !HTTPS(t.ListingURL) || len(t.AllowedApplyHosts) == 0 || t.MaxJobs > maxJobs || t.MaxPages > 2 || t.MaxScripts > 20 || t.MaxScriptBytes > 1000000 || t.MaxResponseBytes > 3000000 || (t.ItemFilterField == "") != (t.ItemFilterRegex == "") {
		return errIdentity
	}
	if direct || t.EndpointVariant == "html_attribute_json" {
		if !allowed(t.ListingURL, t.AllowedSourceHosts...) || t.JobAttributionField == "" || t.JobAttributionRegex == "" {
			return errIdentity
		}
	}
	if t.PaginationURLTemplate != "" && strings.Count(t.PaginationURLTemplate, "{page}") != 1 {
		return errSchema
	}
	if !contains(t.PaginationContract, "", "numeric_page_index") {
		return errSchema
	}
	if t.EndpointVariant == "snap_async_jobs_cache_v1" && (strings.TrimRight(t.ListingURL, "/") != "https://careers.snap.com/jobs" || t.EmbeddedScriptSelector != "script" || t.EmbeddedJSONPath != "data.body" || t.IDField != "_source.id" || t.TitleField != "_source.title" || t.URLField != "_source.id" || t.JobAttributionField != "_source.jobPostingSite" || t.JobAttributionRegex != `^Snap Inc\.$` || t.ApplyURLTemplate != "https://careers.snap.com/job?id={id}") {
		return errIdentity
	}
	last, raw := -1, 0
	seen := map[string]bool{}
	for page := 1; page <= 1000; page++ {
		link := first(strings.ReplaceAll(t.PaginationURLTemplate, "{page}", str(page)), t.ListingURL)
		if !allowed(link, append([]string{host(t.ListingURL)}, t.AllowedSourceHosts...)...) {
			return errIdentity
		}
		r, e := s.get(link, nil)
		if e != nil {
			return e
		}
		var items []any
		terminal := false
		continuing := false
		if direct {
			var payload any
			if !hasType(r, "json") || !decode(r.body, &payload) {
				return errSchema
			}
			items = array(jsonAt(payload, t.EmbeddedJSONPath))
			if items == nil {
				return errSchema
			}
			if t.CompleteCollectionTotalField != "" {
				n := integer(jsonAt(payload, t.CompleteCollectionTotalField))
				if n != len(items) {
					return errConflict
				}
				if e = s.total(n); e != nil {
					return e
				}
			}
			if t.PaginationContract != "" {
				result := obj(at(payload, "result"))
				signals, e := querySignals(result)
				if e != nil {
					return e
				}
				if signals.total != nil {
					if e = s.total(*signals.total); e != nil {
						return e
					}
				} else if s.Declared {
					return errConflict
				}
				pagination := obj(result["pagination"])
				if n := integer(pagination["currentPage"]); n != page {
					return errConflict
				}
				n := integer(pagination["lastPage"])
				if n < 0 {
					n = integer(pagination["pageCount"])
				}
				if n >= 0 {
					if n < page || last >= 0 && last != n {
						return errConflict
					}
					last = n
					terminal = page == n
					continuing = page < n
				} else if last >= 0 {
					return errConflict
				}
				if next := pagination["nextPage"]; next != nil && integer(next) != page+1 {
					return errConflict
				}
				if terminal && yes(signals.more) || continuing && no(signals.more) {
					return errConflict
				}
				terminal = terminal || no(signals.more)
				continuing = continuing || yes(signals.more)
			}
		} else {
			if !hasType(r, "html") {
				return errSchema
			}
			doc := document(r.body)
			if rejectedPage(doc) {
				return errBlocked
			}
			items, e = s.scriptItems(doc)
			if e != nil {
				return e
			}
		}
		s.verified()
		raw += len(items)
		if raw > 20000 || flight && raw > 1000 {
			return errLimit
		}
		s.Accounted = ptr(raw)
		for _, x := range items {
			m := obj(x)
			if m == nil {
				return errSchema
			}
			if t.JobAttributionField != "" {
				proof := scalar(jsonAt(m, t.JobAttributionField))
				if proof == "" || !matches(t.JobAttributionRegex, proof) || matches(t.JobAttributionExcludeRegex, proof) {
					return errIdentity
				}
			}
			if t.ItemFilterField != "" {
				v := scalar(jsonAt(m, t.ItemFilterField))
				if v == "" {
					return errRecord
				}
				if !matches(t.ItemFilterRegex, v) {
					continue
				}
			}
			j, e := t.embeddedJob(m, link)
			if e != nil {
				s.Rejected++
				continue
			}
			if seen[j.ID] {
				return errLoop
			}
			seen[j.ID] = true
			if e = s.add(j); e != nil {
				return e
			}
		}
		if s.Rejected > 0 && len(s.Jobs) == 0 {
			return errRecord
		}
		if s.Declared {
			if raw > *s.Total || raw == *s.Total && continuing || raw < *s.Total && terminal {
				return errConflict
			}
			if raw == *s.Total {
				return nil
			}
		}
		if terminal || len(items) == 0 {
			if continuing {
				return errConflict
			}
			s.end("terminal_page")
			return nil
		}
		if t.PaginationURLTemplate == "" {
			if continuing || t.PaginationContract != "" {
				return errUnproven
			}
			s.atomic()
			return nil
		}
		if e = s.wait(s.ctx, 100*time.Millisecond); e != nil {
			return e
		}
	}
	return errLimit
}
func (s *scan) scriptItems(doc *node) ([]any, error) {
	t := s.Target
	v := t.EndpointVariant
	selector := t.EmbeddedScriptSelector
	if v == "json_ld_job_posting" {
		selector = `script[type="application/ld+json"]`
	}
	nodes := selectAll(doc, selector)
	if len(nodes) == 0 {
		return nil, errSchema
	}
	if v == "next_flight_collection" {
		return flightItems(nodes, t)
	}
	if v == "snap_async_jobs_cache_v1" {
		const prefix = "window.ASYNC_DATA_CONTROLLER_CACHE ="
		const key = `jobs--{"location":[],"role":[],"team":[],"type":[]}`
		var rows []any
		for _, n := range nodes {
			raw := content(n)
			_, tail, ok := strings.Cut(raw, prefix)
			if !ok {
				continue
			}
			if len(raw) > t.MaxScriptBytes || rows != nil || strings.Contains(tail, prefix) {
				return nil, errSchema
			}
			d := json.NewDecoder(strings.NewReader(tail))
			d.UseNumber()
			var cache Object
			if d.Decode(&cache) != nil || len(cache) != 1 {
				return nil, errSchema
			}
			if rest := strings.TrimSpace(tail[d.InputOffset():]); rest != "" && !strings.HasPrefix(rest, ";") {
				return nil, errSchema
			}
			rows = array(at(cache[key], "data.body"))
			if rows == nil {
				return nil, errSchema
			}
			for _, x := range rows {
				if field(x, "_id") != field(x, "_source.id") || !strings.HasPrefix(field(x, "_index"), "jobs_") || field(x, "_source.External_Posting") != "1" {
					return nil, errIdentity
				}
			}
		}
		if rows == nil {
			return nil, errSchema
		}
		return rows, nil
	}
	if len(nodes) > t.MaxScripts {
		return nil, errLimit
	}
	if v == "public_json_reference" {
		ref := absolute(t.ListingURL, attr(nodes[0], t.ReferenceURLAttribute))
		if len(nodes) != 1 || ref != t.EndpointURL || !HTTPS(ref) {
			return nil, errIdentity
		}
		r, e := s.detail(ref)
		if e != nil {
			return nil, e
		}
		var data any
		if !hasType(r, "json") || !decode(r.body, &data) {
			return nil, errSchema
		}
		rows := array(jsonAt(data, t.EmbeddedJSONPath))
		if rows == nil {
			return nil, errSchema
		}
		return rows, nil
	}
	var out []any
	for _, n := range nodes {
		raw := content(n)
		switch v {
		case "html_attribute_json":
			if len(nodes) != 1 {
				return nil, errSchema
			}
			raw = attr(n, t.ReferenceURLAttribute)
		case "inline_json", "json_ld_job_posting", "next_data":
			if attr(n, "src") != "" {
				return nil, errIdentity
			}
		default:
			return nil, errSchema
		}
		if len(raw) > t.MaxScriptBytes {
			return nil, errLimit
		}
		var data any
		if !decode(raw, &data) {
			return nil, errSchema
		}
		if v == "json_ld_job_posting" {
			if graph := at(data, "@graph"); graph != nil {
				data = graph
			}
			for _, x := range itemsOf(data) {
				if fold(field(x, "@type")) == "jobposting" {
					out = append(out, x)
				}
			}
		} else {
			rows := array(jsonAt(data, t.EmbeddedJSONPath))
			if rows == nil {
				return nil, errSchema
			}
			out = append(out, rows...)
		}
	}
	return out, nil
}
func flightItems(nodes []*node, t Target) ([]any, error) {
	const prefix = "self.__next_f.push("
	marker := compact(t.EmbeddedJSONPath) + ":"
	wrapped, matched := 0, 0
	var rows []any
	for _, n := range nodes {
		body := strings.TrimSpace(content(n))
		if !strings.HasPrefix(body, prefix) {
			continue
		}
		wrapped++
		if wrapped > 100 || len(body) > t.MaxScriptBytes {
			return nil, errLimit
		}
		var data []any
		if attr(n, "src") != "" || !strings.HasSuffix(body, ")") || !decode(body[len(prefix):len(body)-1], &data) || len(data) != 2 {
			return nil, errSchema
		}
		stream, ok := data[1].(string)
		if !ok || integer(data[0]) != 1 {
			continue
		}
		_, tail, ok := strings.Cut(stream, marker)
		if !ok {
			continue
		}
		matched++
		if matched > t.MaxScripts || rows != nil {
			return nil, errSchema
		}
		d := json.NewDecoder(strings.NewReader(tail))
		d.UseNumber()
		if d.Decode(&rows) != nil || rows == nil || strings.Contains(tail[d.InputOffset():], marker) {
			return nil, errSchema
		}
	}
	if rows == nil {
		return nil, errSchema
	}
	return rows, nil
}
