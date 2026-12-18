package ping

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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
		if !unit(c.Weight) || !validPatterns(c.Patterns) {
			return fmt.Errorf("invalid weight or patterns in domains.%s", name)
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

func (p *Profile) international() bool {
	return p != nil && p.Geography.Relocate && contains("international", p.Geography.Acceptable...)
}

func unit(f float64) bool { return f >= 0 && f <= 1 }
func nonempty(list []string) bool {
	for i, s := range list {
		list[i] = strings.TrimSpace(s)
		if list[i] == "" {
			return false
		}
	}
	return len(list) > 0
}

// The profile uses negative alphanumeric boundaries for AI/ML, C++ and
// DoD. These matches are boolean, so consuming the boundary is equivalent.
var profileBoundaries = strings.NewReplacer("(?<![A-Za-z0-9])", "(?:^|[^A-Za-z0-9])", "(?![A-Za-z0-9])", "(?:[^A-Za-z0-9]|$)")

func profilePattern(pattern string) *regexp.Regexp {
	return re("(?i)" + profileBoundaries.Replace(pattern))
}
func validPatterns(list []string) bool {
	if !nonempty(list) {
		return false
	}
	for _, v := range list {
		if profilePattern(v) == nil {
			return false
		}
	}
	return true
}

func LoadProfile(path string) (*Profile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Candidate struct {
			Profile `yaml:",inline"`
			Scoring struct {
				Weights map[string]float64 `yaml:"component_weights"`
				Blend   map[string]float64 `yaml:"ranking_blend"`
				Multi   float64            `yaml:"multi_domain_points_per_weight"`
				Cap     float64            `yaml:"multi_domain_bonus_cap"`
			}
		} `yaml:"candidate_profile"`
	}
	p := &doc.Candidate.Profile
	p.Term.Preferred, p.Term.Unknown, p.Term.Mismatch = -1, -1, -1
	p.Duration.Unknown, p.Duration.Unlisted = -1, -1
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	p.Name = first(p.Name, strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)))
	p.Term.Season = fold(p.Term.Season)
	t := p.Term
	if t.Year < 2000 || t.Month < 1 || t.Month > 12 || t.Season == "" || t.Penalty < 0 || !unit(t.Preferred) || !unit(t.Unknown) || !unit(t.Mismatch) {
		return nil, fmt.Errorf("invalid target_term")
	}
	if len(p.Domains) == 0 || p.Arrangement == nil {
		return nil, fmt.Errorf("missing candidate_profile domains or work_arrangement")
	}
	if len(p.Duration.Scores) == 0 || !unit(p.Duration.Unknown) || !unit(p.Duration.Unlisted) {
		return nil, fmt.Errorf("invalid duration scores")
	}
	for months, v := range p.Duration.Scores {
		if months <= 0 || !unit(v) {
			return nil, fmt.Errorf("invalid duration score for %d months", months)
		}
	}
	if !nonempty(p.Geography.Acceptable) || !nonempty(p.Geography.Preferred) {
		return nil, fmt.Errorf("empty geography list")
	}
	for _, k := range []string{"canada", "united_states", "international", "unknown"} {
		if _, ok := p.Geography.Scores[k]; !ok {
			return nil, fmt.Errorf("missing geography score for %s", k)
		}
	}
	for k, v := range p.Geography.Scores {
		if !unit(v) {
			return nil, fmt.Errorf("invalid geography score for %s", k)
		}
	}
	d := p.Defense
	if !nonempty(d.Companies) || !validPatterns(d.Decisive) || !validPatterns(d.Context) {
		return nil, fmt.Errorf("invalid defense_exclusion")
	}
	sc := doc.Candidate.Scoring
	p.Weights, p.Multi, p.Cap = sc.Weights, sc.Multi, sc.Cap
	if !(p.Multi >= 0 && p.Cap >= 0 && p.Cap <= 100) || math.IsInf(p.Multi, 0) {
		return nil, fmt.Errorf("invalid multi-domain scoring")
	}
	var sum float64
	for _, key := range []string{"domains", "term", "duration", "geography"} {
		v, ok := p.Weights[key]
		if !ok || !unit(v) {
			return nil, fmt.Errorf("invalid component weight %s", key)
		}
		sum += v
	}
	if len(p.Weights) != 4 || math.Abs(sum-1) > 1e-9 {
		return nil, fmt.Errorf("component weights must sum to one")
	}
	var role, pref bool
	p.Role, role = sc.Blend["role_relevance"]
	p.Preference, pref = sc.Blend["candidate_preference"]
	if !role || !pref || !unit(p.Role) || !unit(p.Preference) || math.Abs(p.Role+p.Preference-1) > 1e-9 {
		return nil, fmt.Errorf("invalid ranking_blend")
	}
	return p, nil
}

func patternCount(list []string, text string) int {
	n := 0
	for _, v := range list {
		if profilePattern(v).MatchString(text) {
			n++
		}
	}
	return n
}

func (j Job) roleLabel() string { return j.Title + " " + strings.Join(j.Departments, " ") }

func (p *Profile) defenseWork(j Job) bool {
	name := func(s string) string { return strings.TrimSpace(re(`[^a-z0-9]+`).ReplaceAllString(fold(s), " ")) }
	company := name(j.Company)
	if slices.ContainsFunc(p.Defense.Companies, func(other string) bool { return company == name(other) }) {
		return true
	}
	label := j.roleLabel()
	return patternCount(p.Defense.Decisive, label+" "+j.Description) > 0 || patternCount(p.Defense.Context, label) > 0 || patternCount(p.Defense.Context, j.Description) >= 2
}
