package ping

import (
	"encoding/json"
	"io"
	"slices"
	"strings"

	"golang.org/x/net/html"
)

const shopURL = "https://www.shopify.com/careers"
const shopRole = `^/careers/[a-z0-9]+(?:-[a-z0-9]+)*_([a-f0-9-]{36})$`
const rfc4122ID = `^[0-9a-f]{8}-[0-9a-f]{4}-[1-5][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`
const streamMarker = "window.__reactRouterContext.streamController.enqueue("

func shopify(s *scan) error {
	t := s.Target
	if t.Name != "Shopify" || !contains(t.EndpointVariant, "", "react_router_careers_roles_v1", "react_router_atomic_collection") {
		return errIdentity
	}
	r, e := s.get(shopURL, nil)
	if e != nil {
		return e
	}
	if !hasType(r, "html") {
		return errSchema
	}
	doc := document(r.body)
	if t.EndpointVariant == "react_router_careers_roles_v1" {
		if e = shopRoles(s, doc); e != nil {
			return e
		}
		s.verified()
		return s.total(len(s.Jobs))
	}
	route, e := shopStream(doc, "jobPostingsWithJobs")
	if e != nil {
		return e
	}
	for _, entry := range array(route["jobPostingsWithJobs"]) {
		m := obj(at(entry, "jobPosting"))
		id, ats, link := field(m, "id"), field(m, "jobId"), field(m, "externalLink")
		if !matches(rfc4122ID, id) || !matches(rfc4122ID, ats) || field(entry, "job.id") != ats || !slices.Contains(labels(at(entry, "job.jobPostingIds"), ""), id) || m["isListed"] != true || m["status"] != "Published" || m["applyLink"] != link || !contains(link, shopURL+"?ashby_jid="+id, shopURL+"/?ashby_jid="+id) {
			return errIdentity
		}
		j := t.job("custom:shopify", id, clean(field(m, "title")), clean(field(m, "locationExternalName", "locationName", "workplaceType")), link)
		j.Updated = field(m, "updatedAt", "publishedDate")
		j.Offices = unique(j.Location)
		j.Departments = unique(field(m, "departmentName"))
		j.Raw = Object{"platform": "shopify", "endpoint_variant": "react_router_atomic_collection", "collection_key": "jobPostingsWithJobs", "posting_id": id, "ats_job_id": ats}
		if e = s.add(j); e != nil {
			return e
		}
	}
	s.verified()
	s.atomic()
	return nil
}
func shopRoles(s *scan, doc *node) error {
	canonical := selectAll(doc, `link[rel="canonical"]`)
	sections := selectAll(doc, "section#find-your-quest")
	if len(canonical) != 1 || attr(canonical[0], "href") != shopURL || len(sections) != 1 || one(doc, `[rel~="next"]`) != nil {
		return errIdentity
	}
	section := sections[0]
	var route Object
	if data := selectAll(doc, "#rmx-data"); len(data) != 0 {
		if len(data) != 1 || one(doc, `script#rmx-data[type="application/json"]:not([src])`) == nil || strings.Contains(content(doc), streamMarker) {
			return errSchema
		}
		payload, e := strictJSON(content(data[0]))
		if e != nil {
			return e
		}
		for k, c := range obj(at(payload, "h")) {
			if field(c, "exportName") != "RoleBrowser" {
				continue
			}
			if route != nil || !re(`^h[0-9a-f]{8}$`).MatchString(k) || !re(`^https://shopify-assets\.shopifycdn\.com/shopifycloud/world/brochure/shopify-dotcom-production/assets/remix3/RoleBrowser\.island-[A-Za-z0-9_-]+\.js$`).MatchString(field(c, "moduleUrl")) || field(c, "props.id") != "find-your-quest" {
				return errIdentity
			}
			mounts := 0
			for n := range section.Descendants() {
				if n.Type == html.CommentNode && strings.TrimSpace(n.Data) == "rmx:h:"+k {
					mounts++
				}
			}
			if mounts != 1 {
				return errIdentity
			}
			route = obj(at(c, "props"))
		}
	} else {
		m, e := shopStream(doc, "roles")
		if e != nil {
			return e
		}
		if m["isCareersUplift"] != true {
			return errIdentity
		}
		route = m
	}
	roles := array(route["roles"])
	if len(roles) == 0 {
		return errSchema
	}
	if e := atomicCheck(route, len(roles)); e != nil {
		return e
	}
	paths := []string{}
	for _, x := range roles {
		id, href, loc := field(x, "id"), field(x, "href"), clean(field(x, "location"))
		if !matches(rfc4122ID, id) || capture(shopRole, href) != id || loc == "" {
			return errIdentity
		}
		paths = append(paths, href)
		j := s.Target.job("custom:shopify", id, clean(field(x, "title")), loc, "https://www.shopify.com"+href)
		j.Raw = Object{"platform": "shopify", "endpoint_variant": s.Target.EndpointVariant, "posting_id": id}
		j.Offices = unique(loc)
		j.Departments = unique(field(x, "discipline"))
		if e := s.add(j); e != nil {
			return e
		}
	}
	status := selectAll(section, `p[role=status][aria-atomic=true]`)
	label := str(len(roles)) + " role"
	if len(roles) != 1 {
		label += "s"
	}
	if len(status) != 1 || clean(content(status[0])) != label {
		return errConflict
	}
	var visible []string
	var more []*node
	for _, a := range selectAll(section, "a[href]") {
		if h := attr(a, "href"); capture(shopRole, h) != "" {
			visible = append(visible, h)
		}
	}
	for _, a := range selectAll(section, "button") {
		if clean(content(a)) == "Load more" {
			more = append(more, a)
		}
	}
	if len(visible) == 0 || len(visible) > len(paths) || !slices.Equal(visible, paths[:len(visible)]) {
		return errIdentity
	}
	if len(visible) == len(paths) {
		if len(more) != 0 {
			return errConflict
		}
		return nil
	}
	if len(more) != 1 || attr(more[0], "type") != "button" || attr(more[0], "aria-controls") == "" {
		return errUnproven
	}
	var controlled *node
	for _, n := range selectAll(section, "[id]") {
		if attr(n, "id") == attr(more[0], "aria-controls") {
			if controlled != nil {
				return errIdentity
			}
			controlled = n
		}
	}
	var links []string
	for _, n := range selectAll(controlled, "a[href]") {
		links = append(links, attr(n, "href"))
	}
	if !slices.Equal(visible, links) {
		return errConflict
	}
	return nil
}
func shopStream(doc *node, key string) (Object, error) {
	var route Object
	for _, script := range selectAll(doc, "script") {
		_, tail, ok := strings.Cut(content(script), streamMarker)
		if !ok {
			continue
		}
		var encoded string
		var values []any
		if !decode(strings.TrimSuffix(strings.TrimSpace(tail), ");"), &encoded) || !decode(encoded, &values) {
			return nil, errSchema
		}
		root, e := devalue(values)
		if e != nil {
			return nil, e
		}
		m := obj(at(root, "loaderData.($locale)/careers"))
		if _, ok = m[key]; !ok {
			continue
		}
		if route != nil || len(array(m[key])) == 0 {
			return nil, errSchema
		}
		route = m
	}
	if strings.TrimSuffix(field(route, "url"), "/") != shopURL || strings.TrimSuffix(field(route, "canonicalUrl"), "/") != shopURL || route["rootDomain"] != "shopify.com" || route["fileRoutePath"] != "/careers" || route["handle"] != "careers" {
		return nil, errIdentity
	}
	for _, k := range strings.Fields("cursor nextCursor hasMore pagination page pageInfo totalPages query keyword filters") {
		if _, ok := route[k]; ok {
			return nil, errConflict
		}
	}
	return route, nil
}

// Decode indexed references without following a cycle or expanding a shared
// subtree repeatedly. Negative indices encode absent values.
func devalue(values []any) (any, error) {
	memo := map[int]any{}
	var unpack func(any, int) (any, error)
	ref := func(i, depth int) (any, error) {
		if i < 0 {
			return nil, nil
		}
		if i >= len(values) {
			return nil, errSchema
		}
		if v, ok := memo[i]; ok {
			return v, nil
		}
		memo[i] = nil
		v, e := unpack(values[i], depth+1)
		memo[i] = v
		return v, e
	}
	unpack = func(v any, depth int) (any, error) {
		if depth > 256 {
			return nil, errLimit
		}
		child := func(x any) (any, error) {
			if _, ok := x.(json.Number); ok {
				return ref(integer(x), depth)
			}
			return unpack(x, depth+1)
		}
		switch a := v.(type) {
		case Object:
			out := Object{}
			for k, x := range a {
				if matches(`^_\d+$`, k) {
					u, e := ref(number(k[1:]), depth)
					if e != nil {
						return nil, e
					}
					k = str(u)
				}
				if _, exists := out[k]; exists {
					return nil, errSchema
				}
				y, e := child(x)
				if e != nil {
					return nil, e
				}
				out[k] = y
			}
			return out, nil
		case []any:
			out := make([]any, len(a))
			for i, x := range a {
				y, e := child(x)
				if e != nil {
					return nil, e
				}
				out[i] = y
			}
			return out, nil
		}
		return v, nil
	}
	return ref(0, 0)
}

// Reject duplicate keys in identity-bearing JSON documents.
func strictJSON(raw string) (any, error) {
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	var read func(int) (any, error)
	read = func(depth int) (any, error) {
		if depth > 256 {
			return nil, errLimit
		}
		tok, e := d.Token()
		if e != nil {
			return nil, errSchema
		}
		switch tok {
		case json.Delim('{'):
			out := Object{}
			for d.More() {
				key, e := d.Token()
				k, ok := key.(string)
				if e != nil || !ok {
					return nil, errSchema
				}
				if _, exists := out[k]; exists {
					return nil, errSchema
				}
				v, e := read(depth + 1)
				if e != nil {
					return nil, e
				}
				out[k] = v
			}
			if _, e = d.Token(); e != nil {
				return nil, errSchema
			}
			return out, nil
		case json.Delim('['):
			out := []any{}
			for d.More() {
				v, e := read(depth + 1)
				if e != nil {
					return nil, e
				}
				out = append(out, v)
			}
			if _, e = d.Token(); e != nil {
				return nil, errSchema
			}
			return out, nil
		}
		return tok, nil
	}
	v, e := read(0)
	if e != nil {
		return nil, e
	}
	if _, e = d.Token(); e != io.EOF {
		return nil, errSchema
	}
	return v, nil
}
