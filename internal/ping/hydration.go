package ping

import (
	"net/url"
	"strings"
)

func paycor(s *scan) error {
	t := s.Target
	const h = "recruitingbypaycor.com"
	u, e := url.Parse(t.EndpointURL)
	if e != nil || !HTTPS(t.CareersURL) || !allowed(t.EndpointURL, h) || u.Path != "/career/CareerHome.action" || u.Fragment != "" || t.MaxPages != 1 || t.MaxJobs > 50 {
		return errIdentity
	}
	client := fold(u.Query().Get("clientId"))
	if !matches(`^[a-f0-9]{32}$`, client) || len(u.Query()["clientId"]) != 1 {
		return errIdentity
	}
	src := "paycor:" + client
	check := func(raw string) (*node, error) {
		if matches(`captcha|turnstile|cf-chl-|session expired`, raw) {
			return nil, errBlocked
		}
		// Older introductions can return loose table cells without a table.
		// HTML5 parsers discard their attributes outside a row.
		if !matches(`<table\b`, raw) {
			raw = re(`(?i)<(/?)td\b`).ReplaceAllString(raw, "<${1}div")
		}
		doc := document(raw)
		if !matches(t.IdentityRegex, visible(doc)) {
			return nil, errIdentity
		}
		return doc, nil
	}
	r, e := s.get(t.EndpointURL, nil)
	if e != nil {
		return e
	}
	doc, e := check(r.body)
	if e != nil {
		return e
	}
	cards := selectAll(doc, "div.gnewtonCareerGroupRowClass")
	s.verified()
	if len(cards) == 0 {
		if !matches("no open positions|no positions available|currently have no openings", visible(doc)) {
			return errSchema
		}
		return nil
	}
	if len(cards) > 50 {
		return errLimit
	}
	seen := map[string]bool{}
	for i, card := range cards {
		if i >= t.MaxJobs {
			return errLimit
		}
		links := selectAll(card, "div.gnewtonCareerGroupJobTitleClass a[href]")
		if len(links) != 1 {
			return errSchema
		}
		link, title := attr(links[0], "href"), visible(links[0])
		u, e := url.Parse(link)
		if e != nil || !allowed(link, h) || u.Path != "/career/JobIntroduction.action" || len(u.Query()["clientId"]) != 1 || len(u.Query()["id"]) != 1 {
			return errIdentity
		}
		id, cid := u.Query().Get("id"), u.Query().Get("clientId")
		if !matches(`^[a-f0-9]{32}$`, id) || fold(cid) != client || seen[fold(id)] || title == "" {
			return errIdentity
		}
		seen[fold(id)] = true
		loc := text(card, "div.gnewtonCareerGroupJobDescriptionClass")
		r, e := s.detail(link)
		if e == errTransient {
			s.unreadable(src, id, e)
			continue
		}
		if e != nil {
			return e
		}
		detail, e := check(r.body)
		if e != nil {
			return e
		}
		desc, where := text(detail, "#gnewtonJobDescriptionText"), text(detail, "#gnewtonJobLocationInfo")
		forms := selectAll(detail, "form#gravityApplyJob[action]")
		if !strings.Contains(fold(text(detail, "#gnewtonJobPosition")), fold(title)) || desc == "" || loc != "" && where != "" && fold(loc) != fold(where) || len(forms) != 1 {
			return errIdentity
		}
		action := attr(forms[0], "action")
		form, e := url.Parse(action)
		if e != nil || !allowed(action, h) || form.Path != "/career/SubmitResume.action" || len(form.Query()["clientId"]) != 1 || len(form.Query()["id"]) != 1 || fold(form.Query().Get("clientId")) != client || fold(form.Query().Get("id")) != fold(id) {
			return errIdentity
		}
		j := t.job(src, id, title, loc, "https://"+h+form.Path+"?clientId="+cid+"&id="+id)
		j.Description = desc
		j.Offices = unique(loc)
		j.Raw = Object{"platform": "paycor", "client_id": cid, "detail_url": link}
		if e = s.hydrated(j); e != nil {
			return e
		}
	}
	s.atomic()
	return nil
}
func lowerQuery(u *url.URL) url.Values {
	q := url.Values{}
	for k, vs := range u.Query() {
		k = fold(k)
		q[k] = append(q[k], vs...)
	}
	return q
}
func (t Target) redirect(original, next string, listing bool) bool {
	switch t.Family() {
	case "first_party_json":
		return original == t.CareersURL && allowed(next, append([]string{host(original)}, t.AllowedApplyHosts...)...)
	case "peoplesoft":
		if listing {
			return allowed(next, append([]string{host(t.ListingURL)}, t.AllowedSourceHosts...)...)
		}
		a, e := url.Parse(original)
		b, err := url.Parse(next)
		if e != nil || err != nil || !t.apply(next) || a.Path != b.Path {
			return false
		}
		aq, bq := lowerQuery(a), lowerQuery(b)
		if fold(bq.Get("page")) == "hrs_app_schjob_fl" {
			return fold(bq.Get("action")) == "u"
		}
		if fold(bq.Get("page")) != "hrs_app_jbpst_fl" {
			return false
		}
		for _, k := range []string{"jobopeningid", "postingseq", "siteid"} {
			if len(bq[k]) != 1 || bq.Get(k) != aq.Get(k) {
				return false
			}
		}
		return true
	}
	return false
}
func peoplesoft(s *scan) error {
	t := s.Target
	if t.MaxPages != 1 || t.MaxJobs > 100 || len(t.AllowedApplyHosts) == 0 || !HTTPS(t.CareersURL) {
		return errIdentity
	}
	check := func(r response) (*node, error) {
		doc := document(r.body)
		if !hasType(r, "html") || matches("cf-chl-|session expired|verify you are human|captcha challenge", r.body) {
			return nil, errBlocked
		}
		if !matches(t.IdentityRegex, visible(doc)) {
			return nil, errIdentity
		}
		return doc, nil
	}
	r, e := s.get(t.ListingURL, nil)
	if e != nil {
		return e
	}
	doc, e := check(r)
	if e != nil {
		return e
	}
	type candidate struct{ id, title, link, seq string }
	var pending []candidate
	seen := map[string]bool{}
	site := first(t.SiteID, "1")
	for _, a := range selectAll(doc, "a[href]") {
		link := absolute(t.ListingURL, attr(a, "href"))
		u, e := url.Parse(link)
		if e != nil || !contains(host(link), t.AllowedApplyHosts...) {
			continue
		}
		q := lowerQuery(u)
		id, seq := q.Get("jobopeningid"), q.Get("postingseq")
		if fold(q.Get("page")) != "hrs_app_jbpst_fl" || !matches(`^[1-9][0-9]{2,19}$`, id) {
			continue
		}
		if !HTTPS(link) || q.Get("siteid") != site || !matches(`^\d+$`, seq) || seen[id] || len(q["jobopeningid"]) != 1 || len(q["siteid"]) != 1 || len(q["postingseq"]) != 1 {
			return errIdentity
		}
		seen[id] = true
		pending = append(pending, candidate{id, visible(a), link, seq})
	}
	if len(pending) == 0 {
		if matches("no current|no job", visible(doc)) {
			return nil
		}
		return errSchema
	}
	src := "peoplesoft:" + host(pending[0].link) + ":" + site
	s.verified()
	for i, c := range pending {
		if len(pending) > 100 && i >= t.MaxJobs {
			return errLimit
		}
		r, e := s.detail(c.link)
		if e == errTransient {
			s.unreadable(src, c.id, e)
			continue
		}
		if e != nil {
			return e
		}
		doc, e := check(r)
		if e != nil {
			return e
		}
		id, title := text(doc, "#HRS_SCH_WRK2_HRS_JOB_OPENING_ID"), text(doc, "#HRS_SCH_WRK2_POSTING_TITLE")
		apply := false
		for _, a := range selectAll(doc, "a") {
			if visible(a) == "Apply for Job" {
				apply = true
			}
		}
		u, _ := url.Parse(r.url)
		if fold(lowerQuery(u).Get("page")) == "hrs_app_schjob_fl" {
			if apply || title != "" || id != "" {
				return errIdentity
			}
			continue
		}
		if !apply || title == "" || canonical(title) != canonical(c.title) || id != c.id {
			return errIdentity
		}
		j := t.job(src, id, title, text(doc, "#HRS_SCH_WRK_HRS_DESCRLONG"), c.link)
		var parts []string
		for _, n := range selectAll(doc, `[id^="HRS_SCH_PSTDSC_DESCRLONG"]`) {
			parts = append(parts, visible(n))
		}
		j.Description = strings.Join(unique(parts...), "\n\n")
		j.Offices = unique(j.Location)
		j.Raw = Object{"platform": "peoplesoft", "site_id": site, "posting_sequence": c.seq}
		if e = s.hydrated(j); e != nil {
			return e
		}
	}
	s.atomic()
	return nil
}
