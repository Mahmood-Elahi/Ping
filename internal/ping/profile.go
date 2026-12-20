package ping

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"gopkg.in/yaml.v3"
)

type targetTerm struct {
	Year      int     `json:"year"`
	Season    string  `json:"season"`
	Month     int     `yaml:"preferred_start_month" json:"preferred_start_month"`
	Preferred float64 `yaml:"preferred_score" json:"preferred_score"`
	Unknown   float64 `yaml:"unknown_score" json:"unknown_score"`
	Mismatch  float64 `yaml:"mismatch_score" json:"mismatch_score"`
	Penalty   int     `yaml:"explicit_mismatch_penalty" json:"explicit_mismatch_penalty"`
}
type cluster struct {
	Name     string   `json:"name" yaml:"-"`
	Label    string   `json:"label"`
	Weight   float64  `json:"weight"`
	Patterns []string `json:"patterns"`
}
type domains []cluster

// A match explanation follows the configured cluster order, even when a
// later cluster carries more weight.
func (d *domains) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("domains must be a mapping")
	}
	seen := map[string]bool{}
	for i := 0; i < len(n.Content); i += 2 {
		name := n.Content[i].Value
		if seen[name] || name == "" {
			return fmt.Errorf("invalid or duplicate domain %q", name)
		}
		seen[name] = true
		c := cluster{Name: name, Weight: -1}
		if err := n.Content[i+1].Decode(&c); err != nil {
			return err
		}
		if c.Label == "" {
			c.Label = titleCase(name)
		}
		if !validPatterns(c.Patterns) {
			return fmt.Errorf("invalid patterns in domains.%s", name)
		}
		*d = append(*d, c)
	}
	return nil
}
func titleCase(s string) string {
	return cases.Title(language.English).String(strings.ReplaceAll(s, "_", " "))
}

type Profile struct {
	Name     string     `json:"name"`
	Term     targetTerm `yaml:"target_term" json:"target_term"`
	Duration struct {
		Scores   map[int]float64 `json:"scores"`
		Unknown  float64         `yaml:"unknown_score" json:"unknown_score"`
		Unlisted float64         `yaml:"unlisted_score" json:"unlisted_score"`
	} `json:"duration"`
	Geography struct {
		Preferred  []string           `json:"preferred"`
		Acceptable []string           `json:"acceptable"`
		Scores     map[string]float64 `json:"scores"`
		Relocate   bool               `yaml:"willing_to_relocate" json:"willing_to_relocate"`
		Auth       bool               `yaml:"international_work_authorization_required" json:"international_work_authorization_required"`
	} `json:"geography"`
	Arrangement map[string]string `yaml:"work_arrangement" json:"work_arrangement"`
	Domains     domains           `json:"domains"`
	Defense     struct {
		Companies []string `yaml:"company_names" json:"company_names"`
		Decisive  []string `yaml:"decisive_work_patterns" json:"decisive_work_patterns"`
		Context   []string `yaml:"context_work_patterns" json:"context_work_patterns"`
	} `yaml:"defense_exclusion" json:"defense"`
	Weights    map[string]float64 `yaml:"-" json:"component_weights"`
	Role       float64            `yaml:"-" json:"role_relevance_weight"`
	Preference float64            `yaml:"-" json:"candidate_preference_weight"`
	Multi      float64            `yaml:"-" json:"multi_domain_points_per_weight"`
	Cap        float64            `yaml:"-" json:"multi_domain_bonus_cap"`
}

// The profile uses negative alphanumeric boundaries for AI/ML, C++ and
// DoD. These matches are boolean, so consuming the boundary is equivalent.
var profileBoundaries = strings.NewReplacer("(?<![A-Za-z0-9])", "(?:^|[^A-Za-z0-9])", "(?![A-Za-z0-9])", "(?:[^A-Za-z0-9]|$)")

func validPatterns(list []string) bool {
	// Preserve the existing RE2 grammar gate before accepting a custom profile.
	for _, pattern := range list {
		if re("(?i)"+profileBoundaries.Replace(strings.TrimSpace(pattern))) == nil {
			return false
		}
	}
	return true
}

func LoadProfile(path string) (*Profile, error) {
	source, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Candidate struct {
			Profile `yaml:",inline"`
			Scoring struct {
				Weights map[string]float64 `yaml:"component_weights" json:"component_weights"`
				Blend   map[string]float64 `yaml:"ranking_blend" json:"ranking_blend"`
				Multi   float64            `yaml:"multi_domain_points_per_weight" json:"multi_domain_points_per_weight"`
				Cap     float64            `yaml:"multi_domain_bonus_cap" json:"multi_domain_bonus_cap"`
			}
		} `yaml:"candidate_profile"`
	}
	p := &doc.Candidate.Profile
	p.Term.Preferred, p.Term.Unknown, p.Term.Mismatch = -1, -1, -1
	p.Duration.Unknown, p.Duration.Unlisted = -1, -1
	if err := yaml.Unmarshal(source, &doc); err != nil {
		return nil, err
	}
	p.Name = first(p.Name, strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)))
	p.Term.Season = fold(p.Term.Season)
	if !validPatterns(p.Defense.Decisive) || !validPatterns(p.Defense.Context) {
		return nil, fmt.Errorf("invalid defense_exclusion")
	}
	raw, err := json.Marshal(Object{"profile": p, "scoring": doc.Candidate.Scoring})
	if err != nil {
		return nil, fmt.Errorf("invalid profile value")
	}
	w := reviewer()
	defer w.Close()
	data, err := w.evaluate(context.Background(), "profile", Object{"candidate": json.RawMessage(raw)})
	if err != nil {
		return nil, err
	}
	if reason := field(data, "invalid"); reason != "" {
		return nil, fmt.Errorf("candidate profile: %s", reason)
	}
	var result Profile
	if !decode(compact(data), &result) || result.Name == "" {
		return nil, errProtocol
	}
	return &result, nil
}

// Match user-supplied patterns with the same RE2 grammar and linear-time
// engine as the YAML loader. Eligibility and weighting stay in Node.
func patternHits(patterns []string, text string) int {
	n := 0
	for _, pattern := range patterns {
		if matches(profileBoundaries.Replace(pattern), text) {
			n++
		}
	}
	return n
}

func (p *Profile) reviewJob(j Job, scoring bool) any {
	if p == nil {
		return j
	}
	label := j.Title + " " + strings.Join(j.Departments, " ")
	hits := Object{
		"decisive":           patternHits(p.Defense.Decisive, label+" "+j.Description),
		"contextLabel":       patternHits(p.Defense.Context, label),
		"contextDescription": patternHits(p.Defense.Context, j.Description),
	}
	if scoring {
		detail := j.Description + " " + strings.Join(j.Offices, " ")
		domains := make([][2]bool, len(p.Domains))
		for i, d := range p.Domains {
			domains[i] = [2]bool{patternHits(d.Patterns, label) > 0, patternHits(d.Patterns, detail) > 0}
		}
		hits["domains"] = domains
	}
	return struct {
		Job
		Hits Object `json:"hits"`
	}{j, hits}
}
