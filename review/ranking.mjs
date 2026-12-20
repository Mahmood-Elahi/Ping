import * as rules from './rules.mjs'
import { compare, matchRules, roleLabel, unique } from './text.mjs'
import { authorization, restricted, seasons, signals, studentLocation } from './eligibility.mjs'
import { blend, preferences } from './preferences.mjs'

function keywordPoints(title, query) {
  let score = 0
  for (const term of query.split(/[,;]/)) {
    const phrase = term.toLowerCase().trim()
    if (!phrase) continue
    if (title.includes(phrase)) return 18
    const words = phrase.split(/\s+/)
    if (words.every((word) => title.includes(word))) score = Math.max(score, 12)
    else if (words.some((word) => title.includes(word))) score = Math.max(score, 4)
  }
  return score
}

function locationPoints(location, locations) {
  if (!location) return 0
  const text = location.toLowerCase()
  let score = 0
  for (const value of locations ?? []) {
    const target = value.toLowerCase().trim()
    if (!target) continue
    if (target.includes(text) || text.includes(target)) return 8
    if (text.includes('remote')) score = 6
  }
  return score
}

const clamp = (value) => Math.max(0, Math.min(100, value))
function band(score, high, good, possible) {
  if (score >= high) return 'high'
  if (score >= good) return 'good'
  if (score >= possible) return 'possible'
  return 'low'
}
const studentBand = (score) => band(score, 57, 55, 54)

/** Ordinary keyword intent, role evidence, penalty and seniority ceiling. */
export function relevance(job, keywords, locations) {
  const positive = matchRules(
    roleLabel(job) + ' ' + (job.offices ?? []).join(' '),
    rules.positiveRoles,
  )
  const negative = matchRules(job.title, rules.negativeRoles)
  const keyword = keywordPoints(job.title.toLowerCase(), keywords)
  const location = locationPoints(job.location, locations)
  let score = positive.points + negative.points + keyword + location
  if (keyword) positive.names.push('keyword intent match')
  if (location) positive.names.push('target location match')
  if (rules.hardExclusions.test(job.title) || !rules.highSeniority.test(job.title))
    score = Math.min(score, 64)
  score = clamp(score)
  return {
    score,
    band: band(score, 80, 65, 55),
    is_relevant: score >= 65,
    reasons: unique(positive.names),
    penalties: unique(negative.names),
  }
}

export function ordinaryExclusion(job, keywords, locations) {
  if (keywords && !relevance(job, keywords, []).is_relevant) return 'keyword'
  if (
    job.location &&
    unique(locations ?? []).length &&
    locationPoints(job.location, locations) !== 8
  )
    return 'location'
  return ''
}

function seniorSignals(title) {
  const found = []
  for (const name of [
    'senior',
    'staff',
    'principal',
    'director',
    'head',
    'vice president',
    'executive',
  ]) {
    if (new RegExp('\\b' + name + '\\b', 'i').test(title)) found.push(name)
  }
  if (/(?:^|[^A-Za-z])(?:vp|v\.p\.)(?:[^A-Za-z]|$)/i.test(title)) found.push('vp')
  return found
}

/**
 * Go supplies age only for verified posting dates, never discovery dates.
 * @param {import('./eligibility.mjs').Job} job
 * @param {import('./preferences.mjs').Profile|null} profile
 * @param {number|null} age Completed days from the frozen scan clock.
 */
export function scoreStudent(job, profile, age) {
  const { education_eligibility, education_evidence, education_reason } = job.raw_metadata
  const signal = signals(job)
  const titleSignals = unique([...signal.strong, ...signal.contextual])
  const positive = [...titleSignals, ...signal.structured]
  const negative = []
  let score = rules.rolePoints[signal.confidence] ?? 0
  if (signal.confidence) positive.push('student_role:' + signal.confidence)
  const { names: categories, points: priority } = matchRules(job.title, rules.studentCategories)
  score += Math.min(priority, 34)
  if (!categories.length) {
    score -= 5
    negative.push('no_target_domain_match')
  }
  if (rules.partnerTitle.test(job.title)) {
    score -= 3
    negative.push('university_partner_program')
  }
  const location = studentLocation(job)
  if (!profile) {
    const points = rules.locationPoints[location]
    if (points) {
      score += points
      positive.push(location)
    } else if (location.startsWith('excluded_')) {
      score -= 25
      negative.push('outside_canada_us_scope')
    }
  }
  if (education_eligibility === 'undergraduate_allowed') {
    score += 4
    positive.push('education:undergraduate_allowed')
  } else if (education_eligibility === 'ambiguous') {
    score -= 2
    negative.push('education:ambiguous')
  }
  const senior = seniorSignals(job.title)
  if (senior.length) {
    score -= 50
    negative.push(...senior)
  }
  const restrictions = restricted(job)
  if (restrictions.length) {
    score -= 60
    negative.push(...restrictions)
  }
  if (rules.newGrad.test(job.title)) {
    score -= 55
    negative.push('new_grad')
  }
  const terms = seasons(job)
  let boost = 0
  if (!profile && terms.length) {
    boost = 3
    for (const term of terms) {
      if (rules.targetSeasons.includes(term)) {
        boost = 8
        positive.push('target_season:' + term)
      }
    }
    score += boost
  }
  if (Number.isInteger(age) && age >= 0) {
    for (const [days, points] of [
      [14, 8],
      [30, 5],
      [90, 2],
    ]) {
      if (age > days) continue
      score += points
      positive.push(`recent_source_date_within_${days}_days`)
      break
    }
  }
  score = clamp(score)
  const result = {
    score,
    band: studentBand(score),
    matched_categories: categories,
    domain_priority: priority,
    positive_signals: unique(positive),
    negative_signals: unique(negative),
    title_signals: titleSignals,
    matching_rule: signal.rule,
    location_status: location,
    seasons: terms,
    season_boost: boost,
    work_authorization: authorization(job),
    education_eligibility,
    education_evidence,
    education_reason,
  }
  if (!profile) return result
  const pref = preferences(job, profile, location)
  const combined = blend(score, pref, profile)
  const { score: preference, reasons, ...details } = pref
  return {
    ...result,
    ...details,
    role_relevance_score: score,
    role_relevance_band: result.band,
    candidate_preference_score: preference,
    candidate_preference_reasons: reasons,
    score: combined,
    ranking_score: combined,
    band: studentBand(combined),
  }
}

/** Return only computed fields. Original IDs and raw provider data stay in Go. */
export function scoreRow({ job, age }, { student, profile, keywords, locations }) {
  if (!student) {
    const { score, band, reasons, penalties } = relevance(job, keywords, locations)
    return {
      relevance_score: score,
      relevance_band: band,
      relevance_reasons: reasons,
      relevance_penalties: penalties,
    }
  }
  const { band, ...fields } = scoreStudent(job, profile, age)
  return { ...fields, relevance_score: fields.score, relevance_band: band }
}

/** Stable ordering across batches, using the original row index for ties. */
export function rankOrder(rows, { profile, student, limit }) {
  let keys = ['relevance_score']
  if (student)
    keys = profile
      ? [
          'ranking_score',
          'role_relevance_score',
          'candidate_preference_score',
          'domain_match_score',
        ]
      : ['relevance_score', 'domain_priority', 'season_boost']
  const order = rows.map((_, i) => i)
  order.sort((i, j) => {
    const a = rows[i],
      b = rows[j]
    for (const key of keys) {
      if (a[key] !== b[key]) return b[key] - a[key]
    }
    return (
      compare(a.company, b.company) ||
      compare(a.title, b.title) ||
      (student ? compare(a.job_id, b.job_id) : 0)
    )
  })
  return limit > 0 ? order.slice(0, limit) : order
}
