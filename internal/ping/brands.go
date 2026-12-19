package ping

import (
	"encoding/csv"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

type brandMapping struct {
	Child  string   `json:"child_company"`
	Parent string   `json:"parent_company"`
	Source string   `json:"canonical_source"`
	Field  string   `json:"match_field"`
	Values []string `json:"exact_values"`
}

func loadBrands(path string) ([]brandMapping, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var root Object
	if err := yaml.Unmarshal(b, &root); err != nil {
		return nil, err
	}
	mappings := array(root["company_parent_source_mappings"])
	if len(root) != 1 || mappings == nil {
		return nil, fmt.Errorf("invalid parent mapping document")
	}
	names, identities := map[string]bool{}, map[string]bool{}
	out := make([]brandMapping, 0, len(mappings))
	for i, v := range mappings {
		m := obj(v)
		b := brandMapping{Child: field(m, "child_company"), Parent: field(m, "parent_company"), Source: field(m, "canonical_source")}
		invalid := fmt.Errorf("invalid or duplicate parent mapping %d (%s)", i, b.Child)
		keys := []string{"child_company", "parent_company", "canonical_source"}
		if m["match"] != nil || m["status"] != nil {
			keys = append(keys, "status", "match", "official_child_careers_url", "official_parent_search_url")
			if m["status"] != "safe_with_metadata_mapping" || len(obj(m["match"])) != 2 {
				return nil, invalid
			}
			b.Field = field(m, "match.field")
			b.Values = labels(at(m, "match.exact_values"), "")
		} else {
			keys = append(keys, "enabled", "match_field", "match_type", "accepted_values", "display_behavior", "confidence", "evidence")
			if m["enabled"] != true || m["match_type"] != "exact_normalized" || m["display_behavior"] != "child_brand_metadata" || m["confidence"] != "high" || obj(m["evidence"]) == nil {
				return nil, invalid
			}
			b.Field = field(m, "match_field")
			b.Values = labels(m["accepted_values"], "")
		}
		for key := range m {
			if !contains(key, keys...) {
				return nil, invalid
			}
		}
		if b.Child == "" || b.Parent == "" || b.Source == "" || len(b.Values) == 0 || !contains(b.Field, "departments", "raw_metadata.fields.Subsidiary", "raw_metadata.greenhouse_metadata.Acquisition Company") {
			return nil, invalid
		}
		slices.SortFunc(b.Values, foldCompare)
		identity := compact([]any{fold(b.Source), b.Field, folded(b.Values)})
		if names[fold(b.Child)] || identities[identity] {
			return nil, invalid
		}
		names[fold(b.Child)], identities[identity] = true, true
		out = append(out, b)
	}
	slices.SortFunc(out, func(a, b brandMapping) int { return foldCompare(a.Child, b.Child) })
	return out, nil
}

func foldCompare(a, b string) int { return strings.Compare(fold(a), fold(b)) }
func folded(list []string) []string {
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = fold(s)
	}
	return out
}

func (j *Job) annotateBrands(brands []brandMapping) {
	j.Brands = []string{}
	for _, b := range brands {
		if fold(j.Source) != fold(b.Source) || fold(j.Company) != fold(b.Parent) {
			continue
		}
		values := j.Departments
		if b.Field != "departments" {
			values = stringList(at(j.Raw, strings.TrimPrefix(b.Field, "raw_metadata.")))
		}
		if intersects(folded(values), folded(b.Values)) {
			j.Brands = append(j.Brands, b.Child)
		}
	}
	j.Raw = maps.Clone(j.Raw)
	if j.Raw == nil {
		j.Raw = Object{}
	}
	delete(j.Raw, "child_brands")
	if len(j.Brands) > 0 {
		slices.SortFunc(j.Brands, foldCompare)
		j.Raw["child_brands"] = j.Brands
	}
}

func originalCoverage(path string, targets []Target, brands []brandMapping) (Object, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	reader := csv.NewReader(f)
	header, err := reader.Read()
	if err != nil {
		return nil, err
	}
	header[0] = strings.TrimPrefix(header[0], "\ufeff")
	index := slices.Index(header, "company")
	if index < 0 {
		return nil, fmt.Errorf("no company column in original inventory")
	}
	names := map[string]string{}
	for {
		row, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if n := strings.TrimSpace(row[index]); n != "" {
			names[fold(n)] = n
		}
	}
	parents, covered := map[string]bool{}, map[string]bool{}
	for _, t := range targets {
		key := fold(t.Name)
		parents[key] = true
		if n := names[key]; n != "" {
			covered[n] = true
		}
	}
	direct := len(covered)
	children := []string{}
	for _, b := range brands {
		if n := names[fold(b.Child)]; parents[fold(b.Parent)] && n != "" {
			covered[n] = true
			children = append(children, n)
		}
	}
	slices.SortFunc(children, foldCompare)
	return Object{"original_list_total": len(names), "canonical_original_companies_covered": direct,
		"mapped_child_brands_covered": len(children), "total_original_companies_covered": len(covered), "mapped_child_companies": children}, nil
}
