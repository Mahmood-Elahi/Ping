package ping

import (
	"encoding/xml"
	"io"
	"net/url"
	"slices"
	"strings"

	"golang.org/x/net/html"
)

func visible(n *node) string {
	var text []string
	var walk func(*node)
	walk = func(p *node) {
		if p == nil || p.Type == html.ElementNode && contains(p.Data, "script", "style", "template", "noscript") {
			return
		}
		if p.Type == html.TextNode {
			text = append(text, p.Data)
		}
		for c := p.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return clean(strings.Join(text, " "))
}
func canonicalJobURL(raw string) string {
	u, e := url.Parse(raw)
	if e != nil || !HTTPS(raw) {
		return ""
	}
	u.Host = host(raw)
	q := u.Query()
	for k, items := range q {
		key := fold(k)
		if strings.HasPrefix(key, "utm_") || contains(key, "fbclid", "gclid", "gclsrc", "mc_cid", "mc_eid", "ref", "referrer", "source", "trk", "tracking_id") {
			q.Del(k)
		} else {
			slices.Sort(items)
		}
	}
	u.RawQuery = q.Encode()
	u.ForceQuery = false
	u.Fragment = ""
	u.RawFragment = ""
	path := strings.TrimRight(re(`/{2,}`).ReplaceAllString(u.EscapedPath(), "/"), "/")
	u.RawPath = first(path, "/")
	u.Path, e = url.PathUnescape(u.RawPath)
	if e != nil {
		return ""
	}
	return u.String()
}
func regexCount(pattern, body string) int {
	p := re(pattern)
	if p == nil || p.NumSubexp() != 1 {
		return -1
	}
	n := -1
	for _, m := range p.FindAllStringSubmatch(body, -1) {
		x := number(strings.ReplaceAll(m[1], ",", ""))
		if !matches(`^[0-9][0-9,]*$`, m[1]) || x < 0 || n >= 0 && x != n {
			return -1
		}
		n = x
	}
	return n
}

type feedFields map[string][]string

func (f feedFields) value(keys ...string) string {
	for _, k := range keys {
		if v := f[fold(k)]; len(v) > 0 && v[0] != "" {
			return v[0]
		}
	}
	return ""
}
func readFeed(raw string, limit int) (feedFields, []feedFields, error) {
	var rows []feedFields
	root := feedFields{}
	var job feedFields
	depth, level := 0, 0
	seen := false
	var key string
	var buf strings.Builder
	d := xml.NewDecoder(strings.NewReader(raw))
	for {
		tok, e := d.Token()
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, nil, errSchema
		}
		switch v := tok.(type) {
		case xml.Directive:
			return nil, nil, errSchema
		case xml.StartElement:
			depth++
			name := fold(v.Name.Local)
			if depth > 64 {
				return nil, nil, errLimit
			}
			if depth == 1 {
				if seen || name != "source" {
					return nil, nil, errSchema
				}
				seen = true
			} else if depth == 2 && name == "job" {
				if len(rows) >= limit {
					return nil, nil, errLimit
				}
				job = feedFields{}
			} else if depth == 2 || depth == 3 && job != nil {
				key = name
				level = depth
				buf.Reset()
				for _, a := range v.Attr {
					if depth == 2 && name == "link" && fold(a.Name.Local) == "rel" && fold(a.Value) == "next" {
						return nil, nil, errConflict
					}
				}
			}
		case xml.CharData:
			if level != 0 {
				buf.Write(v)
				buf.WriteByte(' ')
			} else if depth == 0 && clean(string(v)) != "" {
				return nil, nil, errSchema
			}
		case xml.EndElement:
			if level == depth {
				f := root
				if job != nil {
					f = job
				}
				f[key] = append(f[key], clean(buf.String()))
				level = 0
			} else if depth == 2 && job != nil {
				rows = append(rows, job)
				job = nil
			}
			depth--
		}
	}
	if depth != 0 || !seen {
		return nil, nil, errSchema
	}
	return root, rows, nil
}
func sourceXML(s *scan) error {
	t := s.Target
	if t.EndpointVariant != "source_jobs_v1" || t.IDField == "" || t.TitleField == "" || t.URLField == "" || !strings.HasPrefix(t.IdentityRegex, "^") || !strings.HasSuffix(t.IdentityRegex, "$") || !allowed(t.EndpointURL, t.AllowedSourceHosts...) || len(t.AllowedApplyHosts) == 0 || t.MaxJobs > 20000 || t.MaxPages != 1 || t.MaxResponseBytes > 8000000 {
		return errIdentity
	}
	for _, k := range append([]string{t.IDField, t.TitleField, t.URLField, t.DateField, t.CompleteCollectionTotalField}, t.LocationFields...) {
		if k != "" && !matches(`^[a-z_][a-z0-9_.-]{0,63}$`, k) {
			return errSchema
		}
	}
	if t.ExternalIDRegex != "" && (re(t.ExternalIDRegex) == nil || re(t.ExternalIDRegex).NumSubexp() != 1) {
		return errSchema
	}
	corroborate := t.ListingTotalRegex != "" || t.ListingIdentityRegex != ""
	if !corroborate && t.CompleteCollectionTotalField == "" {
		return errSchema
	}
	snapshot := func() (int, error) {
		if !allowed(t.ListingURL, t.AllowedSourceHosts...) || strings.ContainsAny(t.ListingURL, "?#") || t.ListingTotalRegex == "" || t.ListingIdentityRegex == "" {
			return 0, errIdentity
		}
		r, e := s.detail(t.ListingURL)
		if e != nil {
			return 0, e
		}
		doc := document(r.body)
		if !matches("^(?:"+t.ListingIdentityRegex+")$", text(doc, "title")) {
			return 0, errIdentity
		}
		return regexCount(t.ListingTotalRegex, visible(one(doc, "body"))), nil
	}
	before := -1
	var e error
	if corroborate {
		before, e = snapshot()
		if e != nil {
			return e
		}
	}
	r, e := s.get(t.EndpointURL, nil)
	if e != nil {
		return e
	}
	root, rows, e := readFeed(r.body, t.MaxJobs)
	if e != nil {
		return e
	}
	publisher := root.value("publisher")
	if len(root["publisher"]) != 1 || fold(publisher) != fold(t.Name) || !matches(t.IdentityRegex, publisher) {
		return errIdentity
	}
	s.verified()
	total := -1
	for _, v := range root[fold(t.CompleteCollectionTotalField)] {
		n := number(v)
		if !matches(`^\d+$`, v) || n < 0 || total >= 0 && total != n {
			return errConflict
		}
		total = n
	}
	for k, vals := range root {
		for _, v := range vals {
			switch strings.ReplaceAll(k, "_", "") {
			case "hasmore":
				if !contains(fold(v), "false", "0") {
					return errConflict
				}
			case "next", "nextpage", "nexturl":
				return errConflict
			case "pagecount", "currentpage":
				if number(v) != 1 {
					return errConflict
				}
			}
		}
	}
	source := "source_xml:" + host(t.EndpointURL)
	seen := map[string]bool{}
	for _, row := range rows {
		req, link := row.value(t.IDField), canonicalJobURL(row.value(t.URLField))
		id, kind := req, "requisition_id"
		if t.ExternalIDRegex != "" {
			id, kind = capture(t.ExternalIDRegex, link), "canonical_url"
		}
		u, e := url.Parse(link)
		if e != nil || !t.apply(link) || u.Path == "/" || contains(link, canonicalJobURL(t.CareersURL), canonicalJobURL(t.ListingURL), canonicalJobURL(t.EndpointURL)) || seen[link] {
			return errIdentity
		}
		seen[link] = true
		for _, v := range []string{id, req} {
			if !matches(`^[a-z0-9][a-z0-9._:/-]{0,199}$`, v) {
				return errRecord
			}
		}
		if t.ExternalIDRegex != "" {
			for _, v := range u.Query()["gh_jid"] {
				if v != "" && v != id {
					return errIdentity
				}
			}
		}
		keys := t.LocationFields
		if len(keys) == 0 {
			keys = []string{"location", "city", "state", "country", "postalcode"}
			if t.LocationField != "" {
				keys = []string{t.LocationField}
			}
		}
		var locs []string
		for _, k := range keys {
			if fold(k) == "location" && row.value("location") != "" {
				locs = row["location"]
				break
			}
			locs = append(locs, row[fold(k)]...)
		}
		locs = unique(locs...)
		j := t.job(source, source+":"+id, row.value(t.TitleField), strings.Join(locs, " | "), link)
		j.Offices = locs
		j.Updated = row.value("date", "pubdate", "published", "updated")
		if t.DateField != "" {
			j.Updated = row.value(t.DateField)
		}
		j.Raw = Object{"platform": "source_xml", "endpoint_variant": t.EndpointVariant, "external_job_id": req, "requisition_id": req, "posting_id": id, "posting_identity_source": kind, "publisher": publisher, "publication_date": j.Updated}
		if e = s.add(j); e != nil {
			return e
		}
	}
	if corroborate {
		after, e := snapshot()
		if e != nil {
			return e
		}
		if before < 0 || after < 0 {
			return errUnproven
		}
		if before != after {
			return errMutation
		}
		if total >= 0 && before != total {
			return errConflict
		}
		total = before
	}
	if total < 0 {
		return errUnproven
	}
	return s.total(total)
}
