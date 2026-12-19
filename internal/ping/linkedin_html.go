package ping

import (
	"net/url"
	"strings"
	"time"
)

const linkedinRoot = "https://www.linkedin.com"

func linkedInURL(raw string) (*url.URL, bool) {
	u, err := url.Parse(raw)
	return u, err == nil && HTTPS(raw) && contains(host(raw), "www.linkedin.com", "linkedin.com")
}
func linkedInJob(raw string) string {
	u, ok := linkedInURL(raw)
	if !ok {
		return ""
	}
	return capture(`^/jobs/view/(?:[^/]+-)?([0-9]{1,24})/?$`, u.Path)
}
func linkedInLink(id string) string {
	if !matches(`^\d{1,24}$`, id) {
		return ""
	}
	return linkedinRoot + "/jobs/view/" + id + "/"
}
func linkedInCard(card *node) (string, error) {
	id := first(attr(card, "data-occludable-job-id"), attr(card, "data-job-id"))
	link := one(card, `a[href*="/jobs/view/"],a[href*="currentJobId="],a[href*="originToLandingJobPostings="]`)
	if card.Data == "a" {
		link = card
	}
	if link != nil {
		raw := absolute(linkedinRoot, attr(link, "href"))
		u, ok := linkedInURL(raw)
		if !ok {
			return "", errIdentity
		}
		ref := linkedInJob(raw)
		if strings.HasPrefix(u.Path, "/jobs/") && ref == "" {
			ref = first(u.Query().Get("currentJobId"), u.Query().Get("originToLandingJobPostings"))
		}
		if ref == "" || id != "" && ref != id {
			return "", errIdentity
		}
		id = ref
	}
	return linkedInLink(id), nil
}
func linkedInLinks(body, finalURL, request string) ([]string, bool, error) {
	u, ok := linkedInURL(finalURL)
	expected, _ := url.Parse(request)
	if !ok || strings.TrimSuffix(u.Path, "/") != "/jobs/search" || expected == nil || first(u.Query().Get("start"), "0") != first(expected.Query().Get("start"), "0") {
		return nil, false, errIdentity
	}
	for _, k := range []string{"keywords", "location", "f_E", "f_TPR", "sortBy"} {
		if v := expected.Query().Get(k); v != "" && fold(u.Query().Get(k)) != fold(v) {
			return nil, false, errIdentity
		}
	}
	root := document(body)
	cards := selectAll(root, `li[data-occludable-job-id],li.jobs-search-results__list-item,li.scaffold-layout__list-item,.job-card-container,[data-job-id]`)
	if len(cards) == 0 {
		cards = selectAll(root, `a[href*="/jobs/view/"],a.job-card-container__link,a.job-card-list__title-link`)
	}
	var links []string
	for _, card := range cards {
		link, err := linkedInCard(card)
		if err != nil {
			return nil, false, err
		}
		if link != "" {
			links = append(links, link)
		}
	}
	if len(links) == 0 && one(root, ".jobs-search-no-results-banner,.jobs-search-no-results,.jobs-search-results-list__no-results") == nil &&
		!matches(`\bno (?:matching )?(?:jobs|results) (?:found|match)`, visible(root)) {
		return nil, false, errSchema
	}
	next := one(root, `.jobs-search-pagination__button--next,button[aria-label="View next page"],button[aria-label="Next"],.artdeco-pagination__button--next`)
	more := next != nil && !disabled(next)
	if next == nil {
		state := text(root, ".jobs-search-pagination__page-state")
		if m := re(`(?i)(\d+)\s+of\s+(\d+)`).FindStringSubmatch(state); m != nil {
			more = number(m[1]) < number(m[2])
		}
	}
	return unique(links...), more, nil
}

func linkedInDetails(body, raw string) (Object, error) {
	if linkedInJob(raw) == "" || body == "" {
		return nil, errIdentity
	}
	root := document(body)
	if id := attr(one(root, ".jobs-details[data-job-id],main[data-job-id]"), "data-job-id"); id != "" && id != linkedInJob(raw) {
		return nil, errIdentity
	}
	main := one(root, "main")
	if main == nil {
		main = root
	}
	read := func(selectors ...string) string {
		for _, s := range selectors {
			if v := visible(one(main, s)); v != "" {
				return v
			}
		}
		return ""
	}
	title := read(".jobs-unified-top-card__job-title,.job-details-jobs-unified-top-card__job-title", "h1[data-test-job-title],h1", ".job-card-container__title,.job-title")
	company := read(".jobs-unified-top-card__company-name,.job-details-jobs-unified-top-card__company-name,[data-test-job-company-name]",
		".jobs-details__top-card-company-url,.jobs-details__top-card-company-name,.company-name", `a[href*="/company/"]`, ".job-card-container__company-name,.artdeco-entity-lockup__subtitle")
	if parts := strings.Split(text(root, "title"), "|"); len(parts) > 1 {
		if title == "" || contains(title, "Jobs", "LinkedIn", "Home") {
			title = clean(parts[0])
		}
		if company == "" && len(parts) > 2 {
			company = clean(parts[1])
		}
	}
	if title == "" || company == "" || contains(company, "LinkedIn Jobs", "Home", "Jobs", "Messaging") || contains(title, "LinkedIn", "Home", "Jobs") {
		return nil, errRecord
	}
	location := read("[data-test-job-location]", ".job-details-jobs-unified-top-card__tertiary-description-container span:first-child,.jobs-unified-top-card__subtitle-secondary-grouping span:first-child",
		".jobs-unified-top-card__bullet,.job-details-jobs-unified-top-card__bullet,.job-card-container__location,.location", ".jobs-unified-top-card__workplace-type")
	date := read(".jobs-unified-top-card__posted-date,[data-test-job-posted-date],.posted-date", ".job-details-jobs-unified-top-card__tertiary-description-container span:nth-child(3)", ".job-card-container__posted-date,time[datetime]")
	description := read(".jobs-description__content,.jobs-description-content,.jobs-box__html-content,[data-test-job-description]", "#job-details,.jobs-description__container,.show-more-less-html__markup")
	info := read(".jobs-company__box,.jobs-company__content,.jobs-company-information")
	insights := texts(main, ".job-details-fit-level-preferences strong,.job-details-jobs-unified-top-card__job-insight,.jobs-unified-top-card__job-insight,.job-details-jobs-unified-top-card__insights li")
	result := Object{"url": raw, "source": "linkedin", "scraped_at": time.Now().Format("2006-01-02T15:04:05.000000"),
		"title": title, "company": company, "location": first(location, "NA"), "description": first(description, "NA"), "date_posted": first(date, attr(one(main, "time"), "datetime"), "NA"),
		"job_insights": first(strings.Join(insights, " | "), "NA"), "company_info": first(info, "NA"), "easy_apply": false, "apply_info": "NA", "hiring_team": "NA", "related_jobs": "NA"}
	for _, part := range append(insights, texts(main, ".job-details-jobs-unified-top-card__tertiary-description-container span,.jobs-unified-top-card__tertiary-description-container span")...) {
		for _, rule := range [][2]string{{"employment_type", `\b(?:full-time|part-time|contract|temporary|internship)\b`}, {"experience_level", `\b(?:entry|senior|director|executive|associate|mid)\b`}, {"work_type", `\b(?:remote|hybrid|on-site)\b`}, {"company_size", `\d+.*employees?`}, {"industry", `\bindustry|sector\b`}} {
			if matches(rule[1], part) {
				result[rule[0]] = part
			}
		}
	}
	for _, btn := range selectAll(main, `button,a[href],.jobs-apply-button`) {
		label := attr(btn, "aria-label") + " " + visible(btn)
		if matches(`\beasy apply\b`, label) {
			result["easy_apply"], result["apply_info"] = true, "Easy Apply"
			break
		}
		if href := attr(btn, "href"); HTTPS(href) && matches(`\bapply\b`, label) {
			result["apply_info"] = href
		}
	}
	if skills := texts(main, `.job-details-jobs-unified-top-card__job-insight-text-button,.jobs-unified-top-card__job-insight-text-button,button[aria-label*="Skills"],[data-test-job-skills] li`); len(skills) > 0 {
		result["skills"] = skills
	}
	team := []Object{}
	for _, member := range selectAll(main, ".jobs-poster,.hirer-card,.job-details-people-who-can-help__section .display-flex.align-items-center") {
		name := text(member, ".jobs-poster__name,strong")
		if name == "" {
			continue
		}
		person := Object{"name": name}
		if s := text(member, ".jobs-poster__title,.hirer-card__job-poster,.text-body-small.t-black"); s != "" {
			person["title"] = s
		}
		if s := text(member, ".hirer-card__connection-degree"); s != "" {
			person["connection_degree"] = s
		}
		if s := attr(one(member, `a[href*="/in/"]`), "href"); s != "" {
			if u, ok := linkedInURL(absolute(linkedinRoot, s)); ok {
				person["linkedin_url"] = linkedinRoot + u.Path
			}
		}
		team = append(team, person)
	}
	if len(team) > 0 {
		result["hiring_team"] = team
	}
	related := []Object{}
	seen := map[string]bool{linkedInLink(linkedInJob(raw)): true}
	for _, card := range selectAll(main, ".js-similar-jobs-list li,.similar-jobs .job-card,.jobs-similar-jobs .job-card-job-posting-card-wrapper") {
		link, err := linkedInCard(card)
		label := text(card, ".artdeco-entity-lockup__title strong,.job-card-job-posting-card-wrapper__title strong,.job-card__title,h3,h4")
		if err != nil || seen[link] || label == "" {
			continue
		}
		m := Object{"title": label}
		if link != "" {
			m["job_url"] = link
			seen[link] = true
		}
		for k, sel := range map[string]string{"company": ".artdeco-entity-lockup__subtitle,.job-card__company-name,.job-card-job-posting-card-wrapper__company", "location": ".artdeco-entity-lockup__caption,.job-card__location", "date": "time,.job-card__date", "insights": ".job-card__insight,.job-card-job-posting-card-wrapper__job-insight-text"} {
			if s := text(card, sel); s != "" {
				m[k] = s
			}
		}
		related = append(related, m)
	}
	if len(related) > 0 {
		result["related_jobs"] = related
	}
	return result, nil
}
