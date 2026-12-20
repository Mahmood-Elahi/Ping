package ping

import (
	"maps"
	"net/url"
	"slices"
	"strings"
)

const wdCap = 2000

type facets = map[string][]string

func (t Target) wdHost() string { return fold(t.Tenant+"."+t.WDSubdomain) + ".myworkdayjobs.com" }
func (t Target) workdaySites() ([]string, error) {
	if !matches(`^[a-z0-9][a-z0-9-]{0,127}$`, t.Tenant) || !matches(`^wd[0-9]{1,4}$`, t.WDSubdomain) || len(t.AppliedFacets) > 1 {
		return nil, errIdentity
	}
	for k, vs := range t.AppliedFacets {
		if !matches(`^[a-z][a-z0-9_]{0,63}$`, k) || len(vs) != 1 || !matches(`^[a-z0-9][a-z0-9_-]{0,127}$`, vs[0]) {
			return nil, errIdentity
		}
	}
	sites := unique(append([]string{t.SiteID}, t.SiteIDs...)...)
	if len(sites) == 0 {
		return nil, errIdentity
	}
	for _, id := range sites {
		if !matches(`^[a-z0-9][a-z0-9_-]{0,127}$`, id) {
			return nil, errIdentity
		}
	}
	b := t.WorkdayIdentity
	if len(b) == 0 {
		return sites, nil
	}
	h := t.wdHost()
	official := b["official_source_url"]
	if !HTTPS(official) || strings.HasSuffix(host(official), ".myworkdayjobs.com") || b["evidence_source"] == "" || !contains(fold(b["official_binding_type"]), "direct_link", "redirect", "embedded_config", "retained_first_party_artifact") || !allowed(b["official_binding_target_url"], t.AllowedApplyHosts...) {
		return nil, errIdentity
	}
	for k, v := range map[string]string{"expected_employer_name": t.Name, "expected_source_scope": t.SourceScope, "expected_workday_tenant": t.Tenant, "expected_workday_hostname": h, "expected_apply_hostname": h} {
		if !strings.EqualFold(b[k], v) {
			return nil, errIdentity
		}
	}
	link := strings.TrimRight(b["official_binding_target_url"], "/")
	for _, site := range sites {
		if !strings.EqualFold(site, b["expected_workday_site"]) {
			continue
		}
		switch b["expected_workday_locale"] {
		case "":
			if strings.EqualFold(link, "https://"+h+"/"+site) {
				return []string{site}, nil
			}
		case "en-US":
			if link == "https://"+h+"/en-US/"+site {
				return []string{site}, nil
			}
		}
	}
	return nil, errIdentity
}

type wdTraversal struct {
	*scan
	endpoint, base, site string
	variant, states      int
	visited              map[string]bool
	union                map[string]Job
}

func workday(s *scan) error {
	t := s.Target
	sites, e := t.workdaySites()
	if e != nil {
		return e
	}
	if t.MaxPages > 25 || t.WorkdayRequestBudget < 1 || t.WorkdayRequestBudget > 2000 || t.WorkdayMaxPartitionDepth < 0 || t.WorkdayMaxPartitionDepth > 3 || t.WorkdayMaxPartitions < 1 || t.WorkdayMaxPartitions > 128 || t.WorkdayMaxJobs < 1 || t.WorkdayMaxJobs > 10000 {
		return errLimit
	}
	if len(t.WorkdayIdentity) > 0 {
		s.verified()
	} else {
		s.Identity = "unproven"
	}
	w := wdTraversal{scan: s, visited: map[string]bool{}, union: map[string]Job{}}
	discover := len(t.WorkdayIdentity) == 0
	try := func(h, site string) (bool, error) {
		w.base = "https://" + h
		w.site = site
		w.endpoint = w.base + "/wday/cxs/" + t.Tenant + "/" + site + "/jobs"
		for w.variant = 0; w.variant < 3; w.variant++ {
			if w.variant > 0 && len(t.AppliedFacets) > 0 {
				break
			}
			root, e := w.page(t.AppliedFacets, 0)
			if e != nil {
				if s.HTTPStatus == 400 {
					discover = false
					continue
				}
				if s.HTTPStatus == 404 || s.HTTPStatus == 422 {
					continue
				}
				return true, e
			}
			return true, w.walk(root, t.AppliedFacets)
		}
		return false, errStale
	}
	for _, site := range sites {
		if done, e := try(t.wdHost(), site); done {
			return e
		}
	}
	if discover {
		seeds := unique(t.SearchURL, t.CareersURL, "https://"+t.wdHost()+"/"+sites[0])
		seen := map[string]bool{}
		for _, seed := range seeds {
			r, e := s.detail(seed)
			if e != nil {
				if e == errTransient || e == errLimit {
					return e
				}
				continue
			}
			candidates := re(`https://[A-Za-z0-9-]+\.wd[0-9]+\.myworkdayjobs\.com/(?:[a-z]{2}-[A-Z]{2}/)?[A-Za-z0-9_-]+`).FindAllString(r.body, 20)
			for _, raw := range candidates {
				h := host(raw)
				site := raw[strings.LastIndex(raw, "/")+1:]
				if !strings.HasPrefix(h, fold(t.Tenant)+".") || seen[raw] || len(seen) >= 3 || h == t.wdHost() && slices.Contains(sites, site) {
					continue
				}
				seen[raw] = true
				doc, e := s.detail(raw)
				if e != nil {
					continue
				}
				if matches(`["']?tenant["']?\s*[:=]\s*["']`+t.Tenant+`["']`, doc.body) && matches(`["']?siteId["']?\s*[:=]\s*["']`+site+`["']`, doc.body) {
					if done, e := try(h, site); done {
						return e
					}
				}
			}
		}
	}
	return errStale
}

func (w *wdTraversal) page(f facets, offset int) (Object, error) {
	p := Object{"limit": 20, "offset": offset}
	if w.variant == 0 || len(f) > 0 {
		p["appliedFacets"] = f
	}
	if w.variant != 1 || len(f) > 0 {
		p["searchText"] = ""
	}
	m, e := w.send(w.endpoint, p)
	if e != nil {
		return nil, e
	}
	if rows := array(m["jobPostings"]); rows == nil || len(rows) > 20 {
		return nil, errSchema
	}
	if m["totalResults"] != nil {
		if n, ok := m["total"]; ok && integer(n) != integer(m["totalResults"]) {
			return nil, errConflict
		}
		m["total"] = m["totalResults"]
	}
	if v, ok := m["total"]; ok && integer(v) < 0 {
		return nil, errSchema
	}
	if offset == 0 && len(f) > 0 {
		dims := dimensions(m)
		for k, vs := range f {
			if !slices.Contains(dims[k], facetValue{vs[0], integer(m["total"])}) {
				return nil, errIdentity
			}
		}
	}
	return m, nil
}
func (w *wdTraversal) jobs(m Object) ([]Job, error) {
	var jobs []Job
	for _, x := range array(m["jobPostings"]) {
		path := field(x, "externalPath")
		u, e := url.Parse(path)
		if e != nil || !strings.HasPrefix(path, "/job/") || strings.Contains(path, "..") || u.RawQuery != "" || u.Fragment != "" || field(x, "title") == "" {
			return nil, errRecord
		}
		token := strings.TrimRight(path, "/")
		token = token[strings.LastIndex(token, "/")+1:]
		bullets := labels(obj(x)["bulletFields"], "")
		id := first(capture(`(?i)(?:^|_)((?:[A-Z]{1,4})?R\d{4,})$`, token), token)
		for _, v := range bullets {
			if matches(`^[a-z]{0,8}[-_]?\d{1,20}$`, v) && strings.HasSuffix(fold(token), fold(v)) {
				id = v
				break
			}
		}
		loc := clean(field(x, "locationsText"))
		if loc == "" {
			loc = strings.Join(slices.DeleteFunc(bullets, func(v string) bool { return strings.EqualFold(v, id) }), ", ")
		}
		if parts := strings.Split(path, "/"); loc == "" && len(parts) > 3 {
			loc = strings.ReplaceAll(parts[2], "-", " ")
		}
		j := w.Target.job("workday:"+w.Target.Tenant, id, field(x, "title"), loc, w.base+"/en-US/"+w.site+path)
		j.Offices = unique(loc)
		j.Updated = field(x, "postedOn")
		j.Raw["source_posted_at"] = obj(x)["postedOn"]
		jobs = append(jobs, j)
	}
	return jobs, nil
}

func (w *wdTraversal) walk(root Object, f facets) error {
	n := integer(root["total"])
	if n < 0 {
		jobs, e := w.jobs(root)
		w.Jobs = jobs
		if e != nil {
			return e
		}
		return errUnproven
	}
	if e := w.total(n); e != nil {
		return e
	}
	if n > w.Target.WorkdayMaxJobs {
		return errLimit
	}
	if n < wdCap {
		return w.leaf(root, f, n)
	}
	before, e := w.jobs(root)
	if e != nil {
		return e
	}
	if len(before) == 0 {
		return errConflict
	}
	if e = w.split(root, f, n, 1, 0, 0); e != nil {
		return e
	}
	check, e := w.page(f, 0)
	if e != nil {
		return e
	}
	after, e := w.jobs(check)
	if e != nil {
		return e
	}
	if integer(check["total"]) != n || len(after) != len(before) {
		return errMutation
	}
	for i, j := range after {
		if j.ID != before[i].ID || w.union[fold(j.ID)].ID != j.ID {
			return errMutation
		}
	}
	if len(w.union) != n {
		return errConflict
	}
	return nil
}

func (w *wdTraversal) leaf(m Object, f facets, n int) error {
	seen := map[string]bool{}
	for offset := 0; ; offset += 20 {
		if offset > 0 {
			var e error
			m, e = w.page(f, offset)
			if e != nil {
				return e
			}
			if total := integer(m["total"]); total > 0 && total != n {
				return errMutation
			}
		}
		jobs, e := w.jobs(m)
		if e != nil {
			return e
		}
		if len(jobs)+offset > n {
			return errMutation
		}
		for _, j := range jobs {
			k := fold(j.ID)
			if seen[k] {
				return errMutation
			}
			seen[k] = true
			if prior, ok := w.union[k]; ok {
				if prior.Title != j.Title || prior.URL != j.URL || prior.Location != j.Location {
					return errMutation
				}
			} else {
				w.union[k] = j
				w.Jobs = append(w.Jobs, j)
			}
		}
		if len(seen) == n {
			return nil
		}
		if len(jobs) < 20 {
			return errConflict
		}
	}
}

type facetValue struct {
	id string
	n  int
}

func dimensions(m Object) map[string][]facetValue {
	out := map[string][]facetValue{}
	var visit func([]any)
	visit = func(a []any) {
		for _, x := range a {
			k := field(x, "facetParameter")
			values := array(obj(x)["values"])
			if matches(`^[a-z][a-z0-9_]{0,63}$`, k) {
				seen := map[string]bool{}
				for _, v := range values {
					id := field(v, "id")
					n := integer(obj(v)["count"])
					if matches(`^[a-z0-9][a-z0-9_-]{0,127}$`, id) && n >= 0 && !seen[fold(id)] {
						out[k] = append(out[k], facetValue{id, n})
						seen[fold(id)] = true
					}
				}
			}
			if len(values) > 0 {
				visit(values)
			}
		}
	}
	visit(array(m["facets"]))
	return out
}
func cost(n int) (posts, states, estimate int) {
	pages := (n + 19) / 20
	if n < wdCap {
		return pages, 1, pages
	}
	leaves := max(2, (n+wdCap-2)/(wdCap-1))
	return 1 + max(pages, leaves), 1 + leaves, max(pages, leaves) + leaves
}
func (w *wdTraversal) split(m Object, f facets, n, depth, reserved, states int) error {
	var key string
	var values []facetValue
	var best []int
	var pending, needed int
	dims := dimensions(m)
	for _, k := range slices.Sorted(maps.Keys(dims)) {
		if f[k] != nil {
			continue
		}
		var usable []facetValue
		posts, count, estimate, recursive, sum := 0, 0, 0, 0, 0
		for _, v := range dims[k] {
			if v.n == 0 || v.n >= n {
				continue
			}
			usable = append(usable, v)
			sum += v.n
			a, b, c := cost(v.n)
			posts += a
			count += b
			estimate += c
			if v.n >= wdCap {
				recursive++
			}
		}
		if len(usable) < 2 || sum < n || depth > w.Target.WorkdayMaxPartitionDepth || recursive > 0 && depth == w.Target.WorkdayMaxPartitionDepth || w.states+count+states > w.Target.WorkdayMaxPartitions || w.Requests+posts+reserved+1 > w.budget {
			continue
		}
		score := []int{estimate, recursive, sum, count}
		if best == nil || slices.Compare(score, best) < 0 {
			best = score
			key = k
			values = usable
			pending = posts
			needed = count
		}
	}
	if key == "" {
		return errLimit
	}
	for _, v := range values {
		child := maps.Clone(f)
		child[key] = []string{v.id}
		state := compact(child)
		if w.visited[state] {
			return errLoop
		}
		w.visited[state] = true
		w.states++
		a, b, _ := cost(v.n)
		pending -= a
		needed -= b
		page, e := w.page(child, 0)
		if e != nil {
			return e
		}
		if integer(page["total"]) != v.n {
			return errMutation
		}
		if v.n >= wdCap {
			e = w.split(page, child, v.n, depth+1, reserved+pending, states+needed)
		} else {
			e = w.leaf(page, child, v.n)
		}
		if e != nil {
			return e
		}
	}
	return nil
}
