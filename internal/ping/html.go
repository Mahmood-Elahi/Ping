package ping

import (
	"encoding/json"
	"regexp"
	"strings"
	"sync"

	"github.com/andybalholm/cascadia"
	"golang.org/x/net/html"
)

type node = html.Node

func document(s string) *node {
	doc, _ := html.Parse(strings.NewReader(s))
	return doc
}
func selectAll(n *node, selector string) []*node {
	if n == nil || selector == "" {
		return nil
	}
	if selector == ":self" {
		return []*node{n}
	}
	q, e := cascadia.ParseGroup(selector)
	if e != nil {
		return nil
	}
	return cascadia.QueryAll(n, q)
}
func one(n *node, selector string) *node {
	a := selectAll(n, selector)
	if len(a) == 0 {
		return nil
	}
	return a[0]
}
func attr(n *node, k string) string {
	if n != nil {
		for _, a := range n.Attr {
			if a.Key == k {
				return strings.TrimSpace(a.Val)
			}
		}
	}
	return ""
}
func content(n *node) string {
	if n == nil {
		return ""
	}
	var b strings.Builder
	for ch := range n.Descendants() {
		if ch.Type == html.TextNode {
			b.WriteString(ch.Data)
		}
	}
	return b.String()
}
func text(n *node, css string) string { return clean(content(one(n, css))) }
func script(n *node, css string) Object {
	a := selectAll(n, css)
	var m Object
	if len(a) != 1 || !decode(content(a[0]), &m) {
		return nil
	}
	return m
}
func embedded(raw, marker string) Object {
	_, tail, ok := strings.Cut(raw, marker)
	if !ok {
		return nil
	}
	d := json.NewDecoder(strings.NewReader(tail))
	d.UseNumber()
	var m Object
	if d.Decode(&m) != nil {
		return nil
	}
	return m
}

var patterns sync.Map

func re(pattern string) *regexp.Regexp {
	if v, ok := patterns.Load(pattern); ok {
		return v.(*regexp.Regexp)
	}
	p, e := regexp.Compile(pattern)
	if e != nil {
		return nil
	}
	patterns.Store(pattern, p)
	return p
}
func matches(pattern, s string) bool {
	if pattern == "" {
		return false
	}
	p := re("(?i)" + pattern)
	return p != nil && p.MatchString(s)
}
func capture(pattern, s string) string {
	p := re(pattern)
	if p == nil {
		return ""
	}
	m := p.FindStringSubmatch(s)
	if len(m) > 1 {
		return strings.TrimSpace(m[1])
	}
	return ""
}
func null(s string) any {
	if s == "" {
		return nil
	}
	return s
}
func (s *scan) add(j Job) error {
	if j.ID == "" || j.Title == "" || j.Source == "" || !HTTPS(j.URL) {
		return errRecord
	}
	if len(s.Jobs) >= 20000 {
		return errLimit
	}
	s.Jobs = append(s.Jobs, j)
	return nil
}
func (s *scan) unreadable(source, id string, err error) {
	s.Inventory = append(s.Inventory, InventoryItem{id, fold(source)})
	outcome := "rejected"
	if err == errTransient {
		outcome = "unreadable"
	}
	s.Failures = append(s.Failures, Failure{ID: id, Reason: err.Error(), Stage: "hydration", Outcome: outcome, Retryable: err == errTransient})
}
func (s *scan) hydrated(j Job) error {
	s.Inventory = append(s.Inventory, InventoryItem{j.ID, fold(j.Source)})
	return s.add(j)
}
