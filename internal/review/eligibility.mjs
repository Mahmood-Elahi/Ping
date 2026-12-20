import * as rules from './rules.mjs'
import { fold, matchRules, metadata, scalar, scalarText, unique } from './text.mjs'
import { defenseWork, gap, season } from './preferences.mjs'
import { education } from './education.mjs'

/**
 * @typedef {object} Job
 * @property {string} title
 * @property {string} company
 * @property {string} location
 * @property {{decisive:number,contextLabel:number,contextDescription:number,domains?:[boolean,boolean][]}} [hits] RE2 evidence for a configured profile
 * @property {string} job_id
 * @property {string} source
 * @property {string} url
 * @property {string[]} departments
 * @property {string[]} offices
 * @property {string|null} description
 * @property {Record<string,unknown>} raw_metadata
 */
const hasTerm = (text, terms) => terms.some((term) => text.includes(term))
const codes = (location) => location.split(/[,/|]/).map((part) => part.trim())
const includesCode = (parts, list) => parts.some((code) => list.includes(code))

/** Classify the advertised location independently of relocation preferences. */
export function studentLocation({ title = '', location = '' }) {
  const loc = location.trim().toLowerCase()
  if (!loc) return 'manual_review_missing'
  const remote = /\bremote\b/.test(loc)
  if (remote && /\b(?:worldwide|global remote|remote globally|anywhere)\b/.test(loc))
    return 'eligible_worldwide'
  const parts = codes(loc)
  const explicitUS =
    /(?:^|[^a-z])(?:united states|u\.?s\.?a?|us[- ]only)(?:[^a-z]|$)/.test(loc) ||
    /(?:^|[^a-z])(?:u\.?s\.?a?|united states)[- ]only(?:[^a-z]|$)/i.test(title)
  const namedUS = hasTerm(loc, rules.usTerms)
  const us = explicitUS || includesCode(parts, rules.stateCodes) || namedUS
  const explicitCanada =
    includesCode(parts, rules.provinceCodes) ||
    /\b(?:canada|canadian)\b/i.test(title + ' ' + loc) ||
    hasTerm(loc, rules.provinceTerms)
  const canada = explicitCanada || (!us && hasTerm(loc, rules.canadaTerms))
  const outside = includesCode(parts, rules.outsideCodes) || hasTerm(loc, rules.outsideTerms)
  if (outside && !explicitUS && !explicitCanada && !namedUS) return 'excluded_other_location'
  const eligible = remote ? 'eligible_remote_' : 'eligible_'
  if (!(canada && us) && loc.includes('north america')) return eligible + 'north_america'
  if (canada) return eligible + 'canada'
  if (us) {
    if (remote) return 'eligible_remote_us'
    return /\bhybrid\b/.test(loc) ? 'eligible_us_hybrid' : 'eligible_us_onsite'
  }
  if (!outside && remote) return 'eligible_remote_unspecified'
  return 'excluded_other_location'
}

function* metadataValues(raw, keys) {
  for (const { key, value } of metadata(raw)) {
    if (!keys.includes(key)) continue
    for (const item of Array.isArray(value) ? value : [value]) {
      const text = scalar(item)
      if (text) yield text
    }
  }
}

/** Ordered title and structured evidence used by both hydration and review. */
export function signals({ title, raw_metadata: raw }) {
  const strong = matchRules(title, rules.strongTitle).names
  const contextual = matchRules(title, rules.contextTitle).names
  const structured = []
  let corroborated = false
  for (const value of metadataValues(raw, rules.jobTypeKeys)) {
    structured.push(...matchRules(value, rules.strongTitle).names)
    corroborated ||=
      /\bintern(?:ship)?s?\b|\bco\s*(?:[-/]\s*)?op\b|\bstudents?\b|\btemporary\b|\bseasonal\b|\bfixed\s*[- ]?term\b|\bplacement\b/i.test(
        value,
      )
  }
  const result = { strong, contextual, structured, rule: null, confidence: '' }
  if (strong.length) {
    result.rule = 'strong_title:' + strong[0]
    result.confidence = 'explicit_title'
  } else if (structured.length) {
    result.rule = 'structured_job_type:' + structured[0]
    result.confidence = 'structured_metadata'
  } else if (contextual.length && corroborated) {
    result.rule = 'contextual_title+structured_job_type'
    result.confidence = 'contextual_title'
  } else if (contextual.length) {
    for (const value of metadataValues(raw, rules.programKeys)) {
      if (
        matchRules(value, rules.strongTitle).names.length ||
        matchRules(value, rules.contextTitle).names.length
      ) {
        result.rule = 'contextual_title+program_metadata'
        result.confidence = 'contextual_title'
        break
      }
    }
  }
  return result
}

/** Priority is only a hint for bounded acquisition. Six is the nonstudent group. */
export function priority(job) {
  const { rule, confidence } = signals(job)
  if (!rule) return 6
  const location = studentLocation(job)
  const offset = confidence === 'contextual_title' ? 3 : 0
  if (location === 'manual_review_missing') return offset + 1
  if (location === 'excluded_other_location') return offset + 2
  return offset
}

export function restricted(job) {
  const fields = [job.title, ...metadataValues(job.raw_metadata, rules.restrictedKeys)]
  return unique([
    ...matchRules(fields.join(' '), rules.restrictedProgram).names,
    ...matchRules(job.description ?? '', rules.restrictedDescription).names,
  ])
}

/** The first matching gate owns the exclusion reason. */
export function exclude(job, units, profile) {
  const senior = rules.studentSeniority.exec(job.title)?.[0].toLowerCase()
  if (
    senior &&
    !(
      senior === 'manager' &&
      /\b(?:product|program|technical\s+program)\s+managers?\b.*\bintern(?:ship)?s?\b/i.test(
        job.title,
      )
    )
  )
    return { reason: 'seniority' }
  if (rules.newGrad.test(job.title)) return { reason: 'new_grad' }
  if (restricted(job).length) return { reason: 'eligibility' }
  const signal = signals(job)
  if (!signal.rule) return { reason: 'job_type' }
  const annotation = education(units)
  const reason =
    annotation.education_eligibility === 'graduate_only'
      ? 'graduate_only'
      : defenseWork(job, profile)
        ? 'defense'
        : ''
  return { reason, annotation, signal }
}

export function authorization(job) {
  const pairs = []
  for (const { path, key, value } of metadata(job.raw_metadata)) {
    if (hasTerm(key, rules.sponsorKeys)) pairs.push([path, value])
  }
  return Object.fromEntries(pairs)
}

export function seasons(job) {
  const text = job.title + ' ' + scalarText(job.raw_metadata, true)
  const names = {
    fall: 'Fall',
    autumn: 'Fall',
    winter: 'Winter',
    summer: 'Summer',
    spring: 'Spring',
    jan: 'January',
    january: 'January',
    '01': 'January',
    may: 'May',
    '05': 'May',
    sep: 'September',
    sept: 'September',
    september: 'September',
    '09': 'September',
  }
  const out = []
  for (const pattern of [season, '(january|jan|may|september|sept|sep)']) {
    const expression = new RegExp('\\b' + pattern + gap + '(20\\d{2})\\b', 'gi')
    for (const [, term, year] of text.matchAll(expression)) out.push(names[fold(term)] + ' ' + year)
  }
  for (const [, year, month] of text.matchAll(/\b(20\d{2})[-/](01|05|09)(?:[-/]\d{1,2})?\b/g))
    out.push(names[month] + ' ' + year)
  for (const [, year] of text.matchAll(/\b(20\d{2})\s*[-/]?\s*intern(?:ship)?s?\b/gi))
    out.push(year + ' internship')
  return unique(out)
}

/** The legacy matcher is used only to explain newly retained roles. */
export function newlyAccepted(job, signal, location) {
  if (
    /\b(?:senior|staff|principal|manager|director|lead|architect)\b/i.test(job.title) ||
    matchRules(job.title, rules.restrictedProgram.slice(0, 4)).names.length ||
    !/\b(?:intern|internship|co[ -]?op|student|university)\b/i.test(job.title)
  )
    return 'student:' + signal.rule
  const loc = fold(job.location)
  const parts = codes(loc)
  const us =
    hasTerm(loc, rules.usTerms) ||
    /\b(?:united states|u\.?s\.?a?)\b/.test(loc) ||
    includesCode(parts, rules.stateCodes)
  const canada = hasTerm(loc, rules.canadaTerms) || includesCode(parts, rules.provinceCodes)
  if (
    !loc ||
    /\b(?:canada|canadian)\b/i.test(job.title + ' ' + loc) ||
    /\b(?:worldwide|global|anywhere)\b|north america/.test(loc) ||
    (!us && (canada || /\bremote\b/.test(loc)))
  )
    return ''
  return 'location:' + location
}
