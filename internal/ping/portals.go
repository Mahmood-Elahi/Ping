package ping

import (
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/html"
)

func texts(n *node, css string) []string {
	var result []string
	for _, x := range selectAll(n, css) {
		result = append(result, visible(x))
	}
	return unique(result...)
}
func dateLayouts(value string, layouts ...string) string {
	for _, layout := range layouts {
		if d, e := time.Parse(layout, value); e == nil {
			return d.Format(time.DateOnly)
		}
	}
	return dateOnly(value)
}
func markup(n *node) string {
	var b strings.Builder
	if n == nil {
		return ""
	}
	html.Render(&b, n)
	if n.NextSibling != nil && n.NextSibling.Type == html.TextNode {
		b.WriteString(n.NextSibling.Data)
	}
	raw := strings.ReplaceAll(strings.ReplaceAll(b.String(), "&#39;", "'"), "&#34;", `"`)
	if len(raw) <= 10000 {
		return raw
	}
	r := []rune(raw)
	return string(r[:min(10000, len(r))])
}
func (t Target) portalURL(value string) (string, string) {
	base := t.SearchURL
	if t.EndpointVariant == "icims_jibe_api" {
		base = t.EndpointURL
	}
	raw := absolute(base, value)
	if !HTTPS(raw) {
		return "", ""
	}
	link := official(t, base, value)
	u, e := url.Parse(link)
	if e != nil || link == "" {
		return "", ""
	}
	end := capture(`/([0-9]+)/?$`, u.Path)
	if t.Family() == "avature" {
		return link, first(u.Query().Get("jobId"), capture(`(?i)/job-detail/(\d+)(?:/|$)`, u.Path), end)
	}
	id := capture(`/jobs/(\d+)(?:/|$)`, u.Path)
	if id == "" && t.EndpointVariant == "icims_radancy_html" {
		id = end
	}
	if id == "" && t.ApplyURLIDQueryParam != "" {
		values := u.Query()[t.ApplyURLIDQueryParam]
		if len(values) == 1 && matches(`^[a-z0-9][a-z0-9_.-]{0,127}$`, values[0]) {
			id = values[0]
		}
	}
	return link, id
}
func remoteLabels(locs []string) []string {
	var out []string
	for _, x := range locs {
		if matches("remote|hybrid", x) {
			out = append(out, x)
		}
	}
	return unique(out...)
}
func jibe(s *scan) error {
	t := s.Target
	if t.EndpointURL != "https://"+host(t.EndpointURL)+"/api/jobs" || t.Tenant == "" || t.BoardID == "" || len(t.AllowedApplyHosts) == 0 || t.PageSize > 50 {
		return errIdentity
	}
	seen := map[string]bool{}
	allVerified := true
	for page := 1; ; page++ {
		if page > 1 {
			if e := s.wait(s.ctx, 200*time.Millisecond); e != nil {
				return e
			}
		}
		r, e := s.get(t.EndpointURL, Object{"page": page})
		if e != nil {
			return e
		}
		payload, e := r.object()
		rows := array(payload["jobs"])
		total := integer(payload["totalCount"])
		if e != nil || !hasType(r, "json") || rows == nil || total < 0 || integer(payload["count"]) != total || len(rows)+len(seen) > total {
			return errSchema
		}
		if e = s.total(total); e != nil {
			return e
		}
		if len(rows) == 0 && total > 0 {
			return errConflict
		}
		for _, row := range rows {
			m := obj(at(row, "data"))
			tenant := field(m, "client_code")
			if tenant != "" && fold(tenant) != fold(t.Tenant) {
				return errIdentity
			}
			id := field(m, "slug", "req_id")
			link, uid := t.portalURL(field(m, "apply_url"))
			if id == "" || uid != id || field(m, "title") == "" {
				s.Rejected++
				continue
			}
			if seen[id] {
				return errMutation
			}
			seen[id] = true
			if tenant == "" || !t.apply(link) {
				allVerified = false
			}
			locs := unique(strings.Split(field(m, "full_location"), ";")...)
			if len(locs) == 0 {
				locs = stringsFrom(m["location_name"], false)
			}
			for _, v := range array(m["additional_locations"]) {
				locs = append(locs, first(strings.Join(unique(field(v, "city"), field(v, "state"), field(v, "country")), ", "), field(v, "location_name")))
			}
			locs = unique(locs...)
			candidates := append([]string{}, locs...)
			for _, k := range []string{"location_type", "tags1", "tags2", "tags3", "tags4", "tags5"} {
				candidates = append(candidates, stringsFrom(m[k], false)...)
			}
			modes := remoteLabels(candidates)
			if fold(field(m, "location_type")) == "any" && !matches("remote", strings.Join(modes, " ")) {
				modes = append(modes, "Remote")
			}
			display := strings.Join(locs, " | ")
			for _, mode := range modes {
				if !strings.Contains(fold(display), fold(mode)) {
					display = strings.Join(unique(display, mode), " | ")
				}
			}
			groups := append(labels(m["categories"], "name"), stringsFrom(m["category"], false)...)
			j := t.job("icims:"+host(t.EndpointURL)+":"+t.BoardID, "icims:"+t.Tenant+":"+id, clean(field(m, "title")), display, link)
			j.Offices = locs
			j.Departments = unique(append(groups, field(m, "department"))...)
			j.Description = clean(field(m, "description"))
			j.Updated = dateLayouts(field(m, "posted_date"), "1/2/2006", "2006-01-02T15:04:05-0700")
			j.Raw = Object{"platform": "icims", "endpoint_variant": t.EndpointVariant, "tenant": t.Tenant, "board_id": t.BoardID, "external_job_id": id, "work_modes": modes, "job": m}
			if e = s.add(j); e != nil {
				return e
			}
		}
		if s.Rejected > 0 && len(s.Jobs) == 0 {
			return errRecord
		}
		if len(s.Jobs)+s.Rejected == total {
			if allVerified && total > 0 {
				s.verified()
			}
			return nil
		}
		if page*t.PageSize >= total {
			return errUnproven
		}
	}
}
func labelSiblings(card *node, key string) []string {
	var labels []string
	for _, bold := range selectAll(card, "strong") {
		if strings.TrimRight(fold(visible(bold)), ":") != fold(key) {
			continue
		}
		for n := bold.Parent.FirstChild; n != nil; n = n.NextSibling {
			if n.Type == html.ElementNode && n.Data != "strong" {
				labels = append(labels, visible(n))
			}
		}
	}
	return unique(labels...)
}

func (t Target) portalJob(card *node) (Job, error) {
	var locs, groups []string
	var title, link, id, posted string
	switch t.EndpointVariant {
	case "avature_portal_html":
		a := one(card, `h3 a[href*="JobDetail"]`)
		title = visible(a)
		link, id = t.portalURL(attr(a, "href"))
		locs = texts(card, ".list-item-location,.list-item-jobCity,.list-item-jobState,.list-item-jobCountry")
		if len(locs) == 0 {
			locs = labelSiblings(card, "Location")
		}
		groups = append(texts(card, ".list-item-family,.list-item-category"), labelSiblings(card, "Function")...)
		if len(groups) == 0 {
			groups = texts(card, `span[class*="paragraph"]`)
		}
		posted = text(card, ".list-item-posted")
		for _, val := range texts(card, `[class*="article__header__text__subtitle"] > span`) {
			if matches("^posted", val) {
				posted = first(posted, val)
			} else if len(locs) == 0 && !matches(`^req\s*#`, val) {
				locs = append(locs, val)
			}
		}
	case "avature_aem_html":
		a := one(card, `a[class*="job-search-tile__url"]`)
		title = visible(a)
		link, id = t.portalURL(attr(a, "href"))
		groups = texts(card, `[class*="job-search-tile__body"] > p`)
		groups = groups[:min(2, len(groups))]
		details := strings.Join(texts(card, `[class*="job-search-tile__detail"]`), " ")
		locs = unique(capture(`(?i)location\s+(.+)$`, details))
		posted = capture(`(?i)posted\s+(\d{1,2}/\d{1,2}/\d{4})`, details)
	case "avature_radancy_html", "icims_radancy_html":
		a := one(card, `a[data-job-id][href*="/job/"]`)
		link, id = t.portalURL(attr(a, "href"))
		label := attr(a, "data-job-id")
		title = text(a, "h2")
		if t.Family() == "icims" {
			u, e := url.Parse(link)
			if e != nil || label != id || !strings.HasSuffix(strings.TrimRight(u.Path, "/"), "/"+t.BoardID+"/"+id) {
				return Job{}, errIdentity
			}
			title = first(title, strings.Split(visible(a), " Save job")[0])
		} else {
			if id == "" {
				return Job{}, errIdentity
			}
			id = first(label, id)
			title = first(title, attr(a, "data-title"))
		}
		locs = texts(a, ".job-location,.location")
		groups = texts(a, ".category")
		if len(groups) == 0 && t.Family() == "avature" {
			groups = strings.Split(attr(card, "data-category"), "--")
		}
		posted = text(a, ".job-date-posted")
	case "icims_legacy_portal_html":
		a := one(card, `a[href*="/jobs/"][href*="/job"]`)
		link, id = t.portalURL(attr(a, "href"))
		if id == "" {
			return Job{}, errIdentity
		}
		title = first(text(a, "h3"), visible(a))
		for _, g := range selectAll(card, `[class*="iCIMS_JobHeaderTag"]`) {
			switch fold(text(g, "dt")) {
			case "id":
				id = first(text(g, "dd"), id)
			case "category":
				groups = append(groups, text(g, "dd"))
			}
		}
		for _, v := range texts(card, `[class*="header"][class*="left"]`) {
			locs = append(locs, strings.TrimLeft(v, " |"))
		}
	default:
		return Job{}, errSchema
	}
	if id == "" || title == "" || link == "" {
		return Job{}, errRecord
	}
	locs = unique(locs...)
	groups = unique(groups...)
	posted = dateLayouts(re(`(?i)^posted\s*:?\s*`).ReplaceAllString(posted, ""), "1/2/2006", "Jan 2, 2006", "2-Jan-2006")
	src := t.Family() + ":" + host(t.SearchURL)
	key := src + ":" + id
	if t.Family() == "icims" {
		key = "icims:" + t.Tenant + ":" + id
	}
	j := t.job(src+":"+t.BoardID, key, title, strings.Join(locs, " | "), link)
	j.Departments = groups
	j.Offices = locs
	j.Updated = posted
	j.Raw = Object{"platform": t.Family(), "endpoint_variant": t.EndpointVariant, "board_id": t.BoardID, "external_job_id": id, "work_modes": remoteLabels(locs), "listing_html": markup(card)}
	if t.Family() == "icims" {
		j.Raw["tenant"] = t.Tenant
		j.Raw["source_posted_at"] = posted
	}
	return j, nil
}
