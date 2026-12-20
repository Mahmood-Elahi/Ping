package ping

import (
	"html"
	"net/url"
	"slices"
	"strings"
)

type sfRow struct {
	link   *node
	labels []string
	fields map[string][]string
}

func (r *sfRow) put(label, value string) {
	if label != "" && value != "" {
		if _, ok := r.fields[label]; !ok {
			r.labels = append(r.labels, label)
		}
		r.fields[label] = unique(append(r.fields[label], value)...)
	}
}
func sfLayout(n *node) bool {
	return n != nil && n.Data == "td" && len(n.Attr) == 1 && attr(n, "class") == "hidden-phone" && visible(n) == "" && one(n, "*") == nil
}
func direct(n *node, tags ...string) []*node {
	var out []*node
	if n != nil {
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			if contains(ch.Data, tags...) {
				out = append(out, ch)
			}
		}
	}
	return out
}
func (p sfProfile) tableRows(table *node) ([]sfRow, error) {
	headers := map[string]string{}
	seen := map[string]bool{}
	layout := false
	rows := selectAll(table, ".data-row")
	th := selectAll(table, "th")
	volvo := p.mode == "table" && p.search == "https://jobs.volvocars.com/search/" && len(th) == 0
	if volvo {
		controls := map[string]string{"title": "Title", "location": "Location", "referencedate": "Date", "department": "Department"}
		var row *node
		for _, input := range selectAll(table, "tr input[data-column]") {
			if row != nil && ancestor(input, "tr") != row {
				return nil, errSchema
			}
			row = ancestor(input, "tr")
			key := attr(input, "data-column")
			if controls[key] == "" {
				return nil, errSchema
			}
			headers["hdr"+fold(controls[key])] = controls[key]
			delete(controls, key)
		}
		if len(controls) > 0 {
			return nil, errSchema
		}
		if len(rows) > 0 {
			cells := direct(rows[0], "td")
			layout = len(cells) > 0 && sfLayout(cells[len(cells)-1])
		}
	} else {
		if len(th) == 0 {
			return nil, errSchema
		}
		if p.mode != "baseline" {
			row := ancestor(th[0], "tr")
			if row == nil {
				return nil, errSchema
			}
			for _, h := range th {
				if ancestor(h, "tr") != row {
					return nil, errSchema
				}
			}
			cells := direct(row, "td", "th")
			layout = sfLayout(cells[len(cells)-1])
			if len(cells) != len(th) && !(layout && len(cells) == len(th)+1) {
				return nil, errSchema
			}
		}
		for _, h := range th {
			key, label := fold(attr(h, "id")), visible(h)
			if key == "" || label == "" || headers[key] != "" || seen[fold(label)] {
				return nil, errSchema
			}
			headers[key] = label
			seen[fold(label)] = true
		}
	}
	var items []sfRow
	for _, row := range rows {
		links := selectAll(row, "a.jobTitle-link,a.jobtitle-link")
		if len(links) == 0 {
			return nil, errRecord
		}
		item := sfRow{link: links[0], fields: map[string][]string{}}
		for _, a := range links[1:] {
			if attr(a, "href") != attr(item.link, "href") {
				return nil, errConflict
			}
		}
		cells := direct(row, "td")
		if layout {
			if len(cells) == 0 || !sfLayout(cells[len(cells)-1]) {
				return nil, errSchema
			}
			cells = cells[:len(cells)-1]
		}
		if len(cells) != len(headers) {
			return nil, errSchema
		}
		seen = map[string]bool{}
		for _, c := range cells {
			k := fold(attr(c, "headers"))
			label := headers[k]
			if label == "" || seen[k] || volvo && !slices.Contains(strings.Fields(fold(attr(c, "class"))), "col"+fold(label)) {
				return nil, errSchema
			}
			seen[k] = true
			item.put(label, visible(c))
		}
		items = append(items, item)
	}
	return items, nil
}
func (p sfProfile) table(doc *node, off, width int) ([]sfRow, int, int, string, error) {
	var tables []*node
	for _, n := range selectAll(doc, "[id]") {
		if fold(attr(n, "id")) == "searchresults" {
			tables = append(tables, n)
		}
	}
	zero := matches(`\b0\s+most\s+recent\s+jobs\b`, visible(doc))
	var rows []sfRow
	var e error
	if len(tables) == 0 && zero {
		if one(doc, ".jobTitle-link,.jobtitle-link") != nil {
			return nil, 0, 0, "", errConflict
		}
	} else {
		if len(tables) != 1 {
			return nil, 0, 0, "", errSchema
		}
		rows, e = p.tableRows(tables[0])
		if e != nil {
			return nil, 0, 0, "", e
		}
	}
	count := -1
	if zero {
		count = 0
	}
	for _, n := range selectAll(doc, ".paginationLabel,.paginationlabel") {
		m := re(`(?i)Results\s+(\d+)\s*[–-]\s*(\d+)\s+of\s+(\d+)`).FindStringSubmatch(strings.ReplaceAll(visible(n), ",", ""))
		if len(m) == 0 {
			return nil, 0, 0, "", errSchema
		}
		start, end, total := number(m[1]), number(m[2]), number(m[3])
		if count >= 0 && total != count || total > 0 && start != off+1 || total == 0 && start != 0 || end != off+len(rows) || end > total || total > off && len(rows) == 0 {
			return nil, 0, 0, "", errConflict
		}
		count = total
	}
	if count < 0 {
		return nil, 0, 0, "", errSchema
	}
	if width == 0 {
		width = len(rows)
		if count == 0 {
			width = 25
		}
	}
	if width < 1 || width > 25 || len(rows) > width {
		return nil, 0, 0, "", errSchema
	}
	next, e := p.tableNext(doc, off, width, off+len(rows), count)
	return rows, count, width, next, e
}
func (p sfProfile) tiles(doc *node, raw string, off, width int, next *string, params *Object) ([]sfRow, int, int, error) {
	var rows []sfRow
	for _, tile := range selectAll(doc, "li.job-tile") {
		a := one(tile, "a.jobTitle-link,a.jobtitle-link")
		if a == nil {
			return nil, 0, 0, errRecord
		}
		row := sfRow{link: a, fields: map[string][]string{}}
		for _, section := range selectAll(tile, ".section-field") {
			label := visible(one(section, ".section-label"))
			if label == "" {
				for _, token := range []string{"Location", "Date", "Department", "Category", "Function", "Description"} {
					if strings.Contains(fold(attr(section, "class")), fold(token)) {
						label = token
						break
					}
				}
			}
			row.put(label, visible(one(section, `[id$="-value"]`)))
		}
		rows = append(rows, row)
	}
	if off > 0 {
		if *params == nil || len(rows) > width {
			return nil, 0, 0, errSchema
		}
		(*params)["startrow"] = off + width
		return rows, -1, width, nil
	}
	lists := selectAll(doc, "#job-tile-list")
	total := number(capture(`jobRecordsFound\s*:\s*parseInt\("(\d+)"\)`, raw))
	width = number(capture(`jobRecordsPerPage\s*:\s*parseInt\("(\d+)"\)`, raw))
	if len(lists) != 1 || number(attr(lists[0], "data-record-returned")) != len(rows) || width < 1 || width > 100 || len(rows) > width || total < 0 || total > 0 && len(rows) == 0 {
		return nil, 0, 0, errSchema
	}
	if total > len(rows) {
		if capture(`apiEndpoint\s*:\s*"([^"]+)"`, raw) != "tile-search-results" {
			return nil, 0, 0, errSchema
		}
		m := re(`searchQuery\s*:\s*"([^"]*)"`).FindStringSubmatch(raw)
		if len(m) == 0 {
			return nil, 0, 0, errSchema
		}
		q, e := p.destination(absolute(p.search, first(html.UnescapeString(m[1]), p.search)), 0)
		if e != nil {
			return nil, 0, 0, e
		}
		*params = Object{}
		for k, v := range q {
			(*params)[k] = v[0]
		}
		(*params)["startrow"] = width
		*next = absolute(p.search, "/tile-search-results/")
	}
	return rows, total, width, nil
}
func sfDate(raw string) string {
	return dateLayouts(raw, "Jan 2, 2006", "January 2, 2006", "1/2/2006", "1/2/06")
}
func (t Target) sfJob(row sfRow) (Job, string, error) {
	u, e := url.Parse(absolute(t.SearchURL, attr(row.link, "href")))
	if e != nil || !HTTPS(u.String()) || u.Host != host(t.SearchURL) || !strings.Contains(u.Path, "/job/") {
		return Job{}, "", errIdentity
	}
	u.Fragment = ""
	urlID := capture(`/(\d+)/?$`, u.Path)
	if urlID == "" {
		return Job{}, "", errIdentity
	}
	var id, posted string
	var locs, groups, desc []string
	for _, label := range row.labels {
		k, vals := fold(label), row.fields[label]
		if contains(k, "job id", "requisition id") {
			id = first(id, vals[0])
		}
		if strings.Contains(k, "location") || contains(k, "city", "city/state", "address") {
			for _, v := range vals {
				locs = append(locs, re(`\s*[|;]\s*`).Split(v, -1)...)
			}
		}
		if matches("department|category|function|job family", k) {
			groups = append(groups, vals...)
		}
		if strings.Contains(k, "date") && posted == "" {
			posted = sfDate(vals[0])
		}
		if matches("description|summary", k) {
			for _, v := range vals {
				if s := htmlText(v); s != "" {
					desc = append(desc, s)
				}
			}
		}
	}
	id = first(id, urlID)
	src := "sap_successfactors:" + host(t.SearchURL)
	locs = unique(locs...)
	j := t.job(src, src+":"+id, visible(row.link), strings.Join(locs, " | "), u.String())
	j.Offices = locs
	j.Departments = unique(groups...)
	j.Description = strings.Join(desc, "\n\n")
	j.Updated = posted
	j.Raw = Object{"platform": t.Family(), "endpoint_variant": t.EndpointVariant, "external_job_id": id, "url_job_id": urlID, "fields": row.fields}
	return j, urlID, nil
}
