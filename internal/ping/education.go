package ping

import (
	"html"
	"maps"
	"slices"
	"strconv"
	"strings"
)

func normalizedKey(k string) string { return re(`[^a-z0-9]`).ReplaceAllString(fold(k), "") }

// Metadata can be nested in provider-specific objects and lists. Stable
// ordering makes evidence choices reproducible even for unordered objects.
func walkMetadata(v any, visit func(path, key string, item any)) {
	var walk func(any, string)
	walk = func(v any, path string) {
		switch x := v.(type) {
		case Object:
			for _, key := range slices.Sorted(maps.Keys(x)) {
				p := key
				if path != "" {
					p = path + "." + key
				}
				visit(p, normalizedKey(key), x[key])
				walk(x[key], p)
			}
		case []any:
			for i, n := range x {
				walk(n, path+"["+strconv.Itoa(i)+"]")
			}
		}
	}
	walk(v, "")
}
func sentences(s string) []string {
	raw := re(`(?i)<\s*br\s*/?\s*>|<\s*/\s*(?:p|li|div|h[1-6])\s*>`).ReplaceAllString(html.UnescapeString(s), "\n")
	raw = strings.ReplaceAll(tags.ReplaceAllString(raw, " "), "\r", "\n")
	raw = re(`([.!?])\s+([A-Z0-9])`).ReplaceAllString(raw, "$1\n$2")
	var out []string
	for _, part := range strings.Split(raw, "\n") {
		if str := strings.TrimLeft(clean(part), " -•*"); str != "" {
			out = append(out, str)
		}
	}
	return out
}

// Send each source sentence once. Go owns HTML entity decoding, including
// legacy double-encoded descriptions. Node chooses clauses and evidence.
type educationSection struct {
	Key     string         `json:"key"`
	Lines   []string       `json:"lines"`
	Decoded map[int]Object `json:"decoded,omitempty"`
}

func educationSections(j Job) []educationSection {
	var sections []educationSection
	add := func(key, value string) {
		lines := []string{value}
		if key != "title" {
			lines = sentences(value)
		}
		if len(lines) == 0 {
			return
		}
		section := educationSection{key, lines, map[int]Object{}}
		for i, line := range lines {
			decoded := html.UnescapeString(line)
			if decoded == line {
				continue
			}
			parts := strings.Split(line, ";")
			for n, part := range parts {
				parts[n] = html.UnescapeString(part)
			}
			section.Decoded[i] = Object{"line": decoded, "parts": parts}
		}
		sections = append(sections, section)
	}
	add("title", j.Title)
	if j.Description != "" {
		add("description", j.Description)
	}
	walkMetadata(j.Raw, func(_, key string, item any) {
		var kind string
		switch key {
		case "education", "educationlevel", "educationrequirements", "minimumeducation", "minimumeducationlevel", "degree", "degreelevel", "degreerequirements":
			kind = "education"
		case "basicqualifications", "candidateprofile", "eligibility", "minimumqualifications", "preferredqualifications", "qualifications", "requiredqualifications", "requirements":
			kind = "qualification"
		case "description", "fulldescription", "jobdescription", "jobdetails":
			kind = "description"
		default:
			return
		}
		for _, v := range itemsOf(item) {
			if str(v) != "" {
				add(kind, str(v))
			}
		}
	})
	return sections
}
