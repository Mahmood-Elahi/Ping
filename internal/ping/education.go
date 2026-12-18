package ping

import (
	"html"
	"maps"
	"slices"
	"strconv"
	"strings"
)

const (
	undergrad    = `(?:\bundergraduate(?:s|\s+students?|\s+candidates?)?\b|\bbachelor(?:['’]s|s)?(?:\s+(?:degree|program|students?|candidates?))?\b|\bb\.?\s?(?:s|a|sc)\b\.?)`
	standing     = `\b(?:juniors?|seniors?|third[- ]year|fourth[- ]year)\b`
	masters      = `(?:\bmaster(?:['’]s|s)(?:\s+(?:degree|program|students?))?\b|\bmaster(?:\s+degree|\s+of\s+[A-Za-z]+)\b|\bm\.?\s?s\b\.?)`
	phd          = `(?:\bph\.?\s?d\.?\b|\bdoctor(?:al|ate)(?:\s+degree|\s+students?)?\b)`
	mba          = `\bm\.?\s?b\.?\s?a\b\.?`
	jd           = `\bj\.?\s?d\b\.?`
	md           = `\bm\.?\s?d\b\.?`
	professional = `(?:` + mba + "|" + jd + "|" + md + ")"
	postdoc      = `(?:post\s*[- ]?doctor(?:al|ate)|postdocs?)`
	graduate     = `(?:` + masters + "|" + phd + "|" + professional + `|graduate\s+(?:degree|school|program|students?|candidates?)|` + postdoc + `|graduate[- ]level|graduate\s+fellowship|medical\s+residen(?:cy|t))`
	eligibility  = `(?:accept|allow|candidate|eligible|enroll|minimum|must|plus|prefer|program|pursu|qualif|require|student|study)`
	broaden      = `\b(?:(?:exceptional\s+)?candidates?\s+from\s+other\s+backgrounds?\s+(?:are\s+)?(?:welcome|encouraged\s+to\s+apply)|(?:we\s+)?welcome\s+(?:exceptional\s+)?candidates?\s+from\s+other\s+backgrounds?)\b`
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

type educationEvidence struct{ kind, sentence, text string }

func educationUnits(j Job) []educationEvidence {
	units := []educationEvidence{{"title", j.Title, clean(html.UnescapeString(j.Title))}}
	seen := map[string]bool{}
	add := func(kind, val string) {
		list := sentences(val)
		for i, s := range list {
			key := kind + ":" + clean(html.UnescapeString(s))
			if seen[key] {
				continue
			}
			seen[key] = true
			full := s
			if i+1 < len(list) && matches(broaden, list[i+1]) {
				full += " " + list[i+1]
			}
			for _, part := range strings.Split(s, ";") {
				if v := clean(html.UnescapeString(part)); v != "" {
					units = append(units, educationEvidence{kind, full, v})
				}
			}
		}
	}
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
	return units
}

func preferenceOnly(text string) bool {
	return matches(`\b(?:preferred|preference|nice\s+to\s+have|desired|a\s+plus)\b`, text) && !matches(`\b(?:accept(?:ed)?|allow(?:ed)?|eligible|enrolled|minimum|mandatory|must|pursuing|required?)\b`, text)
}
func inclusiveDegrees(text string) bool {
	grads := re("(?i)"+graduate).FindAllStringIndex(text, -1)
	start := 0
	for _, u := range re("(?i)"+undergrad).FindAllStringIndex(text, -1) {
		for start < len(grads) && grads[start][1]+200 < u[0] {
			start++
		}
		for _, g := range grads[start:] {
			if g[0] > u[1]+200 {
				break
			}
			left, right := min(u[1], g[1]), max(u[0], g[0])
			if left >= right {
				continue
			}
			between := text[left:right]
			if len([]rune(between)) > 50 || matches(`\b(?:completed|earned|obtained|preferred|required|currently|pursuing|enrolled|must|followed\s+by|in\s+progress)\b`, between) {
				continue
			}
			if matches(`[,/]|\b(?:or|and)\b`, between) {
				return true
			}
		}
	}
	return false
}
func studentAlternative(text string) bool {
	for _, m := range re(`(?i)\bstudents?\b`).FindAllStringIndex(text, -1) {
		prefix := text[max(0, m[0]-45):m[0]]
		if matches("(?:"+undergrad+"|"+masters+"|"+phd+"|"+professional+`|\bgraduate)\s*$`, prefix) {
			continue
		}
		tail := text[m[1]:min(m[1]+100, len(text))]
		if matches(`\bor\b|\band\b|,`, tail) && matches(postdoc+`|recent\s+graduates?`, tail) {
			return true
		}
	}
	return false
}
func (u educationEvidence) underReason(hasUnder, hasGrad bool) string {
	text := u.text
	if matches(`(?:not\s+(?:available|open|eligible)|ineligible|unavailable)[^.;:]{0,60}`+undergrad, text) {
		return ""
	}
	if matches(standing, text) {
		return "undergraduate_academic_standing"
	}
	if !hasUnder || matches(`\b(?:completed|earned|obtained|holds?|holding|already\s+has|have)\b[^.;:]{0,45}`+undergrad, u.sentence) || preferenceOnly(u.sentence) {
		return ""
	}
	if hasGrad && inclusiveDegrees(text) {
		return "inclusive_degree_levels"
	}
	if matches(`^graduat(?:e|ing)\s+from[^.;:]{0,80}`+undergrad, text) {
		return "undergraduate_enrollment_allowed"
	}
	if matches(undergrad+`[^.;:]{0,100}(?:accept(?:ed)?|allow(?:ed)?|candidates?|eligible|may\s+apply|students?)|(?:accept(?:ed)?|allow(?:ed)?|eligible|open\s+to)[^.;:]{0,140}`+undergrad, text) {
		return "undergraduates_explicitly_eligible"
	}
	if u.kind == "title" || matches(`(?:currently\s+)?(?:enrolled|pursuing|studying(?:\s+towards?)?)[^.;:]{0,100}`+undergrad+"|"+undergrad+`[^.;:]{0,80}(?:students?|candidates?)`, text) {
		return "undergraduate_enrollment_allowed"
	}
	if contains(u.kind, "education", "qualification") || matches(`(?:minimum|requires?|required|must\s+(?:have|hold)|qualifications?)\s*:?[^.;:]{0,100}`+undergrad+"|"+undergrad+`[^.;:]{0,60}(?:required|minimum|qualifications?)`, text) {
		return "bachelors_degree_sufficient"
	}
	return ""
}

func graduateTitle(text string) bool {
	const academic = "(?:" + masters + `|graduate\s+(?:students?|candidates?|fellowship)|` + postdoc + ")"
	return matches(`\(\s*`+phd+`\s*\)`, text) && matches(`\b(?:intern(?:ship)?|students?|researchers?)\b`, text) ||
		matches(phd+`[^.;:]{0,80}\bintern(?:ship)?\b|(?:intern(?:ship)?|student\s+researcher|research\s+intern)\s*(?:[,(/-]\s*|\s+)`+phd, text) ||
		matches(academic+`[^.;:]{0,60}(?:intern(?:ship)?|fellow(?:ship)?|student|co\s*[-/]?\s*op)|(?:intern(?:ship)?|fellow(?:ship)?|student)[^.;:]{0,60}`+academic, text) ||
		matches(mba+`[^.;:]{0,60}(?:intern(?:ship)?|fellow(?:ship)?|program)|\bintern(?:ship)?\b\s*(?:[,(/-]\s*|\s+)`+mba, text) ||
		matches(jd+`\s+(?:candidate\s+)?(?:intern|legal|law|student|fellow)|`+md+`\s+(?:candidate\s+)?(?:intern|clinical|medical|student|resident|fellow)`, text)
}
func graduateTarget(text string) bool {
	return matches(phd+`[^.;:]{0,20}(?:students?|candidates?)\b`, text) ||
		matches("(?:"+masters+"|"+professional+`)[^.;:]{0,30}(?:or|and)[^.;:]{0,30}(?:`+masters+"|"+phd+"|"+professional+`)[^.;:]{0,25}(?:students?|candidates?)\b`, text) ||
		matches(`\bgraduate\s+students?\b[^.;:]{0,60}(?:\bor\b|\band\b|,)[^.;:]{0,40}(?:post\s*[- ]?doctor(?:al|ate)(?:\s+fellows?)?|postdocs?|recent\s+graduates?)`, text) ||
		matches(`^\s*graduate\s+(?:students?|candidates?)\s*\.?\s*$|\b(?:applicants?\s+must\s+be|eligible|open\s+to|seeking|internship\s+is\s+for)[^.;:]{0,35}\bgraduate\s+(?:students?|candidates?)\b`, text)
}
func (u educationEvidence) graduateReason(hasGrad, additional, alternative, broad bool) string {
	text := u.text
	if matches(`(?:not\s+(?:available|open|eligible)|ineligible|unavailable)\s+(?:to|for)\s+`+undergrad+"|"+undergrad+`[^.;:]{0,60}(?:may\s+not|cannot|can't|not\s+eligible)`, text) {
		return "undergraduates_explicitly_unavailable"
	}
	if !hasGrad || broad || preferenceOnly(text) || matches(`\b(?:not|isn't|is\s+not|aren't|are\s+not|no)\b[^.;:]{0,50}\b(?:required|mandatory|must|need|enrolled|enrollment)\b`, text) {
		return ""
	}
	if matches(graduate+`[^.;:]{0,35}(?:preferred|preference|desired|a\s+plus)|(?:preferred|preference|desired)[^.;:]{0,35}`+graduate, text) && !matches(graduate+`[^.;:]{0,35}(?:required|mandatory|must)|(?:currently\s+)?(?:enrolled|pursuing|studying)[^.;:]{0,60}`+graduate, text) {
		return ""
	}
	switch {
	case matches(graduate+`[^.;:]{0,45}\bonly\b|\bonly\b[^.;:]{0,45}`+graduate, text):
		return "graduate_students_only"
	case matches(`\bcurrent(?:ly)?\b[^.;:]{0,30}`+graduate+`|(?:currently\s+)?(?:enrolled|pursuing|studying)[^.;:]{0,80}`+graduate+"|"+graduate+`[^.;:]{0,80}(?:enrollment|currently\s+enrolled|in\s+progress)`, text):
		return "graduate_enrollment_required"
	case !additional && graduateTarget(text):
		return "graduate_student_targeting"
	case matches(`(?:minimum\s+(?:education|degree)|minimum\s+education\s+is)[^.;:]{0,80}`+graduate+`|(?:requires?|required|must\s+(?:have|hold|be)|needs?)\s*:?[^.;:]{0,80}`+graduate+"|"+graduate+`[^.;:]{0,60}(?:required|mandatory|minimum|must\s+have|is\s+required)`, text):
		return "graduate_degree_required"
	case matches(`expected\s+(?:to\s+)?graduat(?:e|ion)[^.;:]{0,120}(?:from|in|with)[^.;:]{0,50}`+graduate, text):
		return "graduate_program_graduation_required"
	case !additional && !alternative && matches(`\b(?:graduate\s+fellowship|post\s*[- ]?doctor(?:al|ate)|postdocs?|medical\s+residen(?:cy|t))\b`, text), matches(mba+`[^.;:]{0,50}(?:leadership\s+development\s+program|internship|fellowship)`, text):
		return "graduate_program_type"
	case u.kind == "education":
		return "graduate_education_field"
	case u.kind == "title" && graduateTitle(text):
		return "graduate_only_title"
	}
	return ""
}
func (u educationEvidence) ambiguousReason(additional, alternative, broad bool) string {
	switch {
	case broad:
		return "graduate_requirement_broadened_by_exception"
	case additional:
		return "graduate_additional_eligibility"
	case alternative:
		return "mixed_student_graduate_categories"
	case preferenceOnly(u.text):
		return "graduate_preference_only"
	case u.kind == "title":
		if matches(masters+"|"+phd+"|"+mba+`|graduate\s+(?:degree|school|program|students?|candidates?)|postdocs?|`+jd+`[^.;:]{0,30}(?:degree|legal|law|student|candidate)|`+md+`[^.;:]{0,30}(?:degree|clinical|medical|student|candidate|resident)`, u.text) {
			return "graduate_title_ambiguous"
		}
	case contains(u.kind, "education", "qualification") || matches(eligibility, u.text):
		return "graduate_terminology_ambiguous"
	}
	return ""
}

type Education struct {
	Eligibility string `json:"education_eligibility"`
	Evidence    string `json:"education_evidence"`
	Reason      string `json:"education_reason"`
	Exclusion   string `json:"exclusion_reason,omitempty"`
}

func (j Job) education() Education {
	var allowed, strong, unavailable, restricted, uncertain Education
	remember := func(dest *Education, result Education) {
		if dest.Eligibility == "" {
			*dest = result
		}
	}
	for _, u := range educationUnits(j) {
		text := u.text
		hasUnder := matches(undergrad, text)
		hasGrad := matches(graduate, text)
		if !hasUnder && !hasGrad && !matches(standing, text) {
			continue
		}
		saveUnder := func(reason string) {
			e := Education{"undergraduate_allowed", u.sentence, reason, ""}
			remember(&allowed, e)
			if reason != "bachelors_degree_sufficient" {
				remember(&strong, e)
			}
		}
		if reason := u.underReason(hasUnder, hasGrad); reason != "" {
			saveUnder(reason)
		}
		if hasGrad && matches(`(?:not\s+required|do(?:es)?\s+not\s+(?:need|require)|no\s+requirement)[^.;:]{0,100}`+graduate+"|"+graduate+`[^.;:]{0,80}(?:not\s+required|optional)`, text) {
			saveUnder("graduate_requirement_not_required")
		}
		additional := hasGrad && !matches(`\bonly\b`, text) && matches(graduate+`[^.;:]{0,55}\balso\s+(?:are\s+)?eligible\b|\balso\s+eligible\b[^.;:]{0,55}`+graduate, text)
		alternative, broad := hasGrad && studentAlternative(text), hasGrad && matches(broaden, u.sentence)
		if reason := u.graduateReason(hasGrad, additional, alternative, broad); reason != "" {
			remember(&restricted, Education{"graduate_only", u.sentence, reason, "graduate_only"})
			if reason == "undergraduates_explicitly_unavailable" {
				remember(&unavailable, Education{"ambiguous", u.sentence, "contradictory_explicit_eligibility", ""})
			}
		} else if hasGrad {
			if reason := u.ambiguousReason(additional, alternative, broad); reason != "" {
				remember(&uncertain, Education{"ambiguous", u.sentence, reason, ""})
			}
		}
	}
	if restricted.Eligibility != "" {
		if allowed.Eligibility != "" && unavailable.Eligibility != "" {
			return unavailable
		}
		if strong.Eligibility != "" {
			return strong
		}
		return restricted
	}
	if allowed.Eligibility != "" {
		return allowed
	}
	if uncertain.Eligibility != "" {
		return uncertain
	}
	return Education{Eligibility: "not_stated", Reason: "no_graduate_restriction_detected"}
}
func (j *Job) annotateEducation() Education {
	e := j.education()
	if j.Raw == nil {
		j.Raw = Object{}
	}
	j.Raw["education_eligibility"] = e.Eligibility
	j.Raw["education_evidence"] = e.Evidence
	j.Raw["education_reason"] = e.Reason
	if e.Exclusion != "" {
		j.Raw["exclusion_reason"] = e.Exclusion
	} else if j.Raw["exclusion_reason"] == "graduate_only" {
		delete(j.Raw, "exclusion_reason")
	}
	return e
}
