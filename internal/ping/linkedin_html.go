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
func linkedInCard(card Object) (string, error) {
	id := field(card, "id")
	if card["href"] != nil {
		raw := absolute(linkedinRoot, field(card, "href"))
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
func linkedInLinks(listing Object, finalURL, request string) ([]string, bool, error) {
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
	cards := array(listing["cards"])
	more, ok := listing["more"].(bool)
	if cards == nil || !ok {
		return nil, false, errSchema
	}
	var links []string
	for _, card := range cards {
		if obj(card) == nil {
			return nil, false, errSchema
		}
		link, err := linkedInCard(obj(card))
		if err != nil {
			return nil, false, err
		}
		if link != "" {
			links = append(links, link)
		}
	}
	if len(links) == 0 && listing["empty"] != true {
		return nil, false, errSchema
	}
	return unique(links...), more, nil
}

func linkedInDetails(detail Object, raw string) (Object, error) {
	if linkedInJob(raw) == "" || detail == nil {
		return nil, errIdentity
	}
	if id := field(detail, "id"); id != "" && id != linkedInJob(raw) {
		return nil, errIdentity
	}
	result := obj(detail["job"])
	title, company := field(result, "title"), field(result, "company")
	if title == "" || company == "" || contains(company, "LinkedIn Jobs", "Home", "Jobs", "Messaging") || contains(title, "LinkedIn", "Home", "Jobs") {
		return nil, errRecord
	}
	result["url"], result["source"], result["scraped_at"] = raw, "linkedin", time.Now().Format("2006-01-02T15:04:05.000000")
	for _, member := range array(result["hiring_team"]) {
		person := obj(member)
		if href := field(person, "href"); href != "" {
			if u, ok := linkedInURL(absolute(linkedinRoot, href)); ok {
				person["linkedin_url"] = linkedinRoot + u.Path
			}
		}
		delete(person, "href")
	}
	related := []Object{}
	seen := map[string]bool{linkedInLink(linkedInJob(raw)): true}
	for _, v := range array(detail["related"]) {
		m := obj(v)
		link, err := linkedInCard(obj(m["card"]))
		if err != nil || seen[link] || field(m, "title") == "" {
			continue
		}
		delete(m, "card")
		if link != "" {
			m["job_url"] = link
			seen[link] = true
		}
		related = append(related, m)
	}
	if len(related) > 0 {
		result["related_jobs"] = related
	}
	return result, nil
}
