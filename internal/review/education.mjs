import { clean } from './text.mjs'

/**
 * Iterate in provider order. A qualification can have a different meaning
 * from the same text in a description. An exception can qualify the previous
 * sentence only when the two belong to the same section.
 * @param {Array<{key:string,lines:string[],decoded?:Record<number,object>}>} sections
 */
export function* clauses(sections) {
  const seen = new Set()
  for (const { key: kind, lines, decoded } of sections) {
    for (const [i, sentence] of lines.entries()) {
      const line = clean(decoded?.[i].line ?? sentence)
      if (kind === 'title') {
        yield { kind, text: line, sentence }
        continue
      }
      const key = kind + ':' + line
      if (seen.has(key)) continue
      seen.add(key)
      for (const part of decoded?.[i].parts ?? sentence.split(';')) {
        const text = clean(part)
        if (text) yield { kind, text, sentence, next: lines[i + 1] }
      }
    }
  }
}

// These patterns describe evidence within one clause. Never combine distant
// degree mentions to infer an inclusive admission rule.
const broaden =
  /\b(?:(?:exceptional\s+)?candidates?\s+from\s+other\s+backgrounds?\s+(?:are\s+)?(?:welcome|encouraged\s+to\s+apply)|(?:we\s+)?welcome\s+(?:exceptional\s+)?candidates?\s+from\s+other\s+backgrounds?)\b/i
const r = String.raw
const matches = (pattern, text) => new RegExp(pattern, 'iu').test(text)
const undergrad = r`(?:\bundergraduate(?:s|\s+students?|\s+candidates?)?\b|\bbachelor(?:['’]s|s)?(?:\s+(?:degree|program|students?|candidates?))?\b|\bb\.?\s?(?:s|a|sc)\b\.?)`
const standing = r`\b(?:juniors?|seniors?|third[- ]year|fourth[- ]year)\b`
const masters = r`(?:\bmaster(?:['’]s|s)(?:\s+(?:degree|program|students?))?\b|\bmaster(?:\s+degree|\s+of\s+[A-Za-z]+)\b|\bm\.?\s?s\b\.?)`
const phd = r`(?:\bph\.?\s?d\.?\b|\bdoctor(?:al|ate)(?:\s+degree|\s+students?)?\b)`
const mba = r`\bm\.?\s?b\.?\s?a\b\.?`
const jd = r`\bj\.?\s?d\b\.?`
const md = r`\bm\.?\s?d\b\.?`
const professional = r`(?:` + mba + '|' + jd + '|' + md + ')'
const postdoc = r`(?:post\s*[- ]?doctor(?:al|ate)|postdocs?)`
const graduate =
  r`(?:` +
  masters +
  '|' +
  phd +
  '|' +
  professional +
  r`|graduate\s+(?:degree|school|program|students?|candidates?)|` +
  postdoc +
  r`|graduate[- ]level|graduate\s+fellowship|medical\s+residen(?:cy|t))`
const eligibility = r`(?:accept|allow|candidate|eligible|enroll|minimum|must|plus|prefer|program|pursu|qualif|require|student|study)`

function inclusiveDegrees(text) {
  const grads = [...text.matchAll(new RegExp(graduate, 'giu'))]
  let start = 0
  for (const u of text.matchAll(new RegExp(undergrad, 'giu'))) {
    while (start < grads.length && grads[start].index + grads[start][0].length + 100 < u.index)
      start++
    for (let i = start; i < grads.length; i++) {
      const g = grads[i]
      if (g.index > u.index + u[0].length + 100) break
      const left = Math.min(u.index + u[0].length, g.index + g[0].length)
      const right = Math.max(u.index, g.index)
      if (left >= right) continue
      const between = text.slice(left, right)
      if (
        [...between].length > 50 ||
        /\b(?:completed|earned|obtained|preferred|required|currently|pursuing|enrolled|must|followed\s+by|in\s+progress)\b/i.test(
          between,
        )
      )
        continue
      if (/[,\/]|\b(?:or|and)\b/i.test(between)) return true
    }
  }
  return false
}

function studentAlternative(text) {
  const bytes = Buffer.from(text)
  let pos = 0,
    previous = 0
  for (const m of text.matchAll(/\bstudents?\b/gi)) {
    pos += Buffer.byteLength(text.slice(previous, m.index))
    previous = m.index
    const prefix = bytes.toString('utf8', Math.max(0, pos - 45), pos)
    if (
      matches(
        '(?:' + undergrad + '|' + masters + '|' + phd + '|' + professional + r`|\bgraduate)\s*$`,
        prefix,
      )
    )
      continue
    const end = pos + m[0].length
    const tail = bytes.toString('utf8', end, end + 100)
    if (/\bor\b|\band\b|,/i.test(tail) && matches(postdoc + r`|recent\s+graduates?`, tail))
      return true
  }
  return false
}

function preferenceOnly(text) {
  return (
    matches(r`\b(?:preferred|preference|nice\s+to\s+have|desired|a\s+plus)\b`, text) &&
    !matches(
      r`\b(?:accept(?:ed)?|allow(?:ed)?|eligible|enrolled|minimum|mandatory|must|pursuing|required?)\b`,
      text,
    )
  )
}

function underReason(u, hasUnder, hasGrad) {
  const text = u.text
  if (
    matches(
      r`(?:not\s+(?:available|open|eligible)|ineligible|unavailable)[^.;:]{0,60}` + undergrad,
      text,
    )
  ) {
    return ''
  }
  if (matches(standing, text)) {
    return 'undergraduate_academic_standing'
  }
  if (
    !hasUnder ||
    matches(
      r`\b(?:completed|earned|obtained|holds?|holding|already\s+has|have)\b[^.;:]{0,45}` +
        undergrad,
      u.sentence,
    ) ||
    preferenceOnly(u.sentence)
  ) {
    return ''
  }
  if (hasGrad && inclusiveDegrees(text)) {
    return 'inclusive_degree_levels'
  }
  if (matches(r`^graduat(?:e|ing)\s+from[^.;:]{0,80}` + undergrad, text)) {
    return 'undergraduate_enrollment_allowed'
  }
  if (
    matches(
      undergrad +
        r`[^.;:]{0,100}(?:accept(?:ed)?|allow(?:ed)?|candidates?|eligible|may\s+apply|students?)|(?:accept(?:ed)?|allow(?:ed)?|eligible|open\s+to)[^.;:]{0,140}` +
        undergrad,
      text,
    )
  ) {
    return 'undergraduates_explicitly_eligible'
  }
  if (
    u.kind === 'title' ||
    matches(
      r`(?:currently\s+)?(?:enrolled|pursuing|studying(?:\s+towards?)?)[^.;:]{0,100}` +
        undergrad +
        '|' +
        undergrad +
        r`[^.;:]{0,80}(?:students?|candidates?)`,
      text,
    )
  ) {
    return 'undergraduate_enrollment_allowed'
  }
  if (
    ['education', 'qualification'].includes(u.kind) ||
    matches(
      r`(?:minimum|requires?|required|must\s+(?:have|hold)|qualifications?)\s*:?[^.;:]{0,100}` +
        undergrad +
        '|' +
        undergrad +
        r`[^.;:]{0,60}(?:required|minimum|qualifications?)`,
      text,
    )
  ) {
    return 'bachelors_degree_sufficient'
  }
  return ''
}

function graduateTitle(text) {
  const academic =
    '(?:' + masters + r`|graduate\s+(?:students?|candidates?|fellowship)|` + postdoc + ')'
  return (
    (matches(r`\(\s*` + phd + r`\s*\)`, text) &&
      matches(r`\b(?:intern(?:ship)?|students?|researchers?)\b`, text)) ||
    matches(
      phd +
        r`[^.;:]{0,80}\bintern(?:ship)?\b|(?:intern(?:ship)?|student\s+researcher|research\s+intern)\s*(?:[,(/-]\s*|\s+)` +
        phd,
      text,
    ) ||
    matches(
      academic +
        r`[^.;:]{0,60}(?:intern(?:ship)?|fellow(?:ship)?|student|co\s*[-/]?\s*op)|(?:intern(?:ship)?|fellow(?:ship)?|student)[^.;:]{0,60}` +
        academic,
      text,
    ) ||
    matches(
      mba +
        r`[^.;:]{0,60}(?:intern(?:ship)?|fellow(?:ship)?|program)|\bintern(?:ship)?\b\s*(?:[,(/-]\s*|\s+)` +
        mba,
      text,
    ) ||
    matches(
      jd +
        r`\s+(?:candidate\s+)?(?:intern|legal|law|student|fellow)|` +
        md +
        r`\s+(?:candidate\s+)?(?:intern|clinical|medical|student|resident|fellow)`,
      text,
    )
  )
}

function graduateTarget(text) {
  return (
    matches(phd + r`[^.;:]{0,20}(?:students?|candidates?)\b`, text) ||
    matches(
      '(?:' +
        masters +
        '|' +
        professional +
        r`)[^.;:]{0,30}(?:or|and)[^.;:]{0,30}(?:` +
        masters +
        '|' +
        phd +
        '|' +
        professional +
        r`)[^.;:]{0,25}(?:students?|candidates?)\b`,
      text,
    ) ||
    matches(
      r`\bgraduate\s+students?\b[^.;:]{0,60}(?:\bor\b|\band\b|,)[^.;:]{0,40}(?:post\s*[- ]?doctor(?:al|ate)(?:\s+fellows?)?|postdocs?|recent\s+graduates?)`,
      text,
    ) ||
    matches(
      r`^\s*graduate\s+(?:students?|candidates?)\s*\.?\s*$|\b(?:applicants?\s+must\s+be|eligible|open\s+to|seeking|internship\s+is\s+for)[^.;:]{0,35}\bgraduate\s+(?:students?|candidates?)\b`,
      text,
    )
  )
}

function graduateReason(u, hasGrad, additional, alternative, broad) {
  const text = u.text
  if (
    matches(
      r`(?:not\s+(?:available|open|eligible)|ineligible|unavailable)\s+(?:to|for)\s+` +
        undergrad +
        '|' +
        undergrad +
        r`[^.;:]{0,60}(?:may\s+not|cannot|can't|not\s+eligible)`,
      text,
    )
  ) {
    return 'undergraduates_explicitly_unavailable'
  }
  if (
    !hasGrad ||
    broad ||
    preferenceOnly(text) ||
    matches(
      r`\b(?:not|isn't|is\s+not|aren't|are\s+not|no)\b[^.;:]{0,50}\b(?:required|mandatory|must|need|enrolled|enrollment)\b`,
      text,
    )
  ) {
    return ''
  }
  if (
    matches(
      graduate +
        r`[^.;:]{0,35}(?:preferred|preference|desired|a\s+plus)|(?:preferred|preference|desired)[^.;:]{0,35}` +
        graduate,
      text,
    ) &&
    !matches(
      graduate +
        r`[^.;:]{0,35}(?:required|mandatory|must)|(?:currently\s+)?(?:enrolled|pursuing|studying)[^.;:]{0,60}` +
        graduate,
      text,
    )
  ) {
    return ''
  }

  if (matches(graduate + r`[^.;:]{0,45}\bonly\b|\bonly\b[^.;:]{0,45}` + graduate, text))
    return 'graduate_students_only'
  if (
    matches(
      r`\bcurrent(?:ly)?\b[^.;:]{0,30}` +
        graduate +
        r`|(?:currently\s+)?(?:enrolled|pursuing|studying)[^.;:]{0,80}` +
        graduate +
        '|' +
        graduate +
        r`[^.;:]{0,80}(?:enrollment|currently\s+enrolled|in\s+progress)`,
      text,
    )
  )
    return 'graduate_enrollment_required'
  if (!additional && graduateTarget(text)) return 'graduate_student_targeting'
  if (
    matches(
      r`(?:minimum\s+(?:education|degree)|minimum\s+education\s+is)[^.;:]{0,80}` +
        graduate +
        r`|(?:requires?|required|must\s+(?:have|hold|be)|needs?)\s*:?[^.;:]{0,80}` +
        graduate +
        '|' +
        graduate +
        r`[^.;:]{0,60}(?:required|mandatory|minimum|must\s+have|is\s+required)`,
      text,
    )
  )
    return 'graduate_degree_required'
  if (
    matches(
      r`expected\s+(?:to\s+)?graduat(?:e|ion)[^.;:]{0,120}(?:from|in|with)[^.;:]{0,50}` + graduate,
      text,
    )
  )
    return 'graduate_program_graduation_required'
  if (
    (!additional &&
      !alternative &&
      matches(
        r`\b(?:graduate\s+fellowship|post\s*[- ]?doctor(?:al|ate)|postdocs?|medical\s+residen(?:cy|t))\b`,
        text,
      )) ||
    matches(mba + r`[^.;:]{0,50}(?:leadership\s+development\s+program|internship|fellowship)`, text)
  )
    return 'graduate_program_type'
  if (u.kind === 'education') return 'graduate_education_field'
  if (u.kind === 'title' && graduateTitle(text)) return 'graduate_only_title'
  return ''
}

function ambiguousReason(u, additional, alternative, broad) {
  if (broad) return 'graduate_requirement_broadened_by_exception'
  if (additional) return 'graduate_additional_eligibility'
  if (alternative) return 'mixed_student_graduate_categories'
  if (preferenceOnly(u.text)) return 'graduate_preference_only'
  if (u.kind === 'title') {
    if (
      matches(
        masters +
          '|' +
          phd +
          '|' +
          mba +
          r`|graduate\s+(?:degree|school|program|students?|candidates?)|postdocs?|` +
          jd +
          r`[^.;:]{0,30}(?:degree|legal|law|student|candidate)|` +
          md +
          r`[^.;:]{0,30}(?:degree|clinical|medical|student|candidate|resident)`,
        u.text,
      )
    ) {
      return 'graduate_title_ambiguous'
    }
  } else if (['education', 'qualification'].includes(u.kind) || matches(eligibility, u.text))
    return 'graduate_terminology_ambiguous'
  return ''
}

/**
 * Choose the first piece of evidence at each confidence level. Explicit
 * undergraduate enrollment overrides a graduate title, a weak minimum does not.
 * @param {Iterable<{kind:string,sentence:string,text:string}>} units
 */
export function education(units) {
  let allowed, strong, unavailable, restricted, uncertain
  for (let u of units) {
    if (u.next && broaden.test(u.next)) u = { ...u, sentence: u.sentence + ' ' + u.next }
    const { text, sentence } = u
    const hasUnder = matches(undergrad, text)
    const hasGrad = matches(graduate, text)
    if (!hasUnder && !hasGrad && !matches(standing, text)) continue
    const result = (eligibility, reason) => ({
      education_eligibility: eligibility,
      education_evidence: sentence,
      education_reason: reason,
    })
    function allow(reason) {
      if (!reason) return
      const item = result('undergraduate_allowed', reason)
      allowed ??= item
      if (reason !== 'bachelors_degree_sufficient') strong ??= item
    }
    allow(underReason(u, hasUnder, hasGrad))
    if (
      hasGrad &&
      matches(
        r`(?:not\s+required|do(?:es)?\s+not\s+(?:need|require)|no\s+requirement)[^.;:]{0,100}` +
          graduate +
          '|' +
          graduate +
          r`[^.;:]{0,80}(?:not\s+required|optional)`,
        text,
      )
    ) {
      allow('graduate_requirement_not_required')
    }
    const additional =
      hasGrad &&
      !/\bonly\b/i.test(text) &&
      matches(
        graduate +
          r`[^.;:]{0,55}\balso\s+(?:are\s+)?eligible\b|\balso\s+eligible\b[^.;:]{0,55}` +
          graduate,
        text,
      )
    const alternative = hasGrad && studentAlternative(text)
    const broad = hasGrad && broaden.test(sentence)
    const reason = graduateReason(u, hasGrad, additional, alternative, broad)
    if (reason) {
      restricted ??= { ...result('graduate_only', reason), exclusion_reason: 'graduate_only' }
      if (reason === 'undergraduates_explicitly_unavailable')
        unavailable ??= result('ambiguous', 'contradictory_explicit_eligibility')
    } else if (hasGrad) {
      const ambiguity = ambiguousReason(u, additional, alternative, broad)
      if (ambiguity) uncertain ??= result('ambiguous', ambiguity)
    }
  }
  if (restricted) return (allowed && unavailable) || strong || restricted
  return (
    allowed ||
    uncertain || {
      education_eligibility: 'not_stated',
      education_evidence: '',
      education_reason: 'no_graduate_restriction_detected',
    }
  )
}
