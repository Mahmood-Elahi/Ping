import { fold, metadata, roleLabel, scalar, scalarText } from './text.mjs'

/** @typedef {import('./eligibility.mjs').Job} Job */
/**
 * @typedef {object} Profile
 * @property {Array<{name:string,label:string,weight:number,patterns:string[]}>} domains
 * @property {{company_names:string[], decisive_work_patterns:string[],context_work_patterns:string[]}} defense
 * @property {{season:string,year:number,preferred_start_month:number,preferred_score:number,mismatch_score:number,unknown_score:number,explicit_mismatch_penalty:number}} target_term
 * @property {{scores:Record<string,number>,unknown_score:number,unlisted_score:number}} duration
 * @property {{scores:Record<string,number>,international_work_authorization_required:boolean,acceptable:string[],willing_to_relocate:boolean}} geography
 * @property {Record<string,number>} component_weights
 * @property {number} role_relevance_weight
 * @property {number} candidate_preference_weight
 * @property {number} multi_domain_points_per_weight
 * @property {number} multi_domain_bonus_cap
 */

const technicalTitle =
  /\b(?:engineer(?:ing)?|developer|scientist|research|firmware|embedded|software|hardware|electrical|computer|robot(?:ics)?|autonom(?:y|ous)|perception|vision|controls?|systems?|architect(?:ure)?|compiler|inference|silicon|asic|fpga|verification|validation|data science|technical|compute|supercomputing|performance tools?)\b/i
const months =
  'january february march april may june july august september october november december'.split(' ')
const month = '(' + months.join('|') + ')'
export const season = '(fall|autumn|winter|summer|spring)'
export const gap = String.raw`\s*[-/'’]?\s*`
const year = String.raw`20\d{2}`

/** Match Go's ties-to-even policy, including component scores ending in .5. */
export function roundEven(value) {
  const low = Math.floor(value)
  return value - low === 0.5 && low % 2 === 0 ? low : Math.round(value)
}
const bounded = (value) => Math.max(0, Math.min(100, roundEven(value)))
const companyKey = (name) =>
  fold(name)
    .replace(/[^a-z0-9]+/g, ' ')
    .trim()

/** @param {Job} job @param {Profile} profile */
export function defenseWork(job, profile) {
  if (!profile) return false
  const defense = profile.defense
  const name = companyKey(job.company)
  if (defense.company_names.some((other) => companyKey(other) === name)) return true
  const { decisive, contextLabel, contextDescription } = job.hits
  if (
    ![decisive, contextLabel, contextDescription].every(
      (value) => Number.isSafeInteger(value) && value >= 0,
    )
  )
    throw new Error('invalid defense evidence')
  return decisive > 0 || contextLabel > 0 || contextDescription >= 2
}

/** @param {Job} job @param {Profile} profile */
function domains(job, profile) {
  const label = roleLabel(job)
  const { domains: hits } = job.hits
  if (!Array.isArray(hits) || hits.length !== profile.domains.length)
    throw new Error('invalid domain evidence')
  const technical = technicalTitle.test(label)
  const names = [],
    weights = [],
    reasons = []
  for (const [index, domain] of profile.domains.entries()) {
    const [inLabel, inDetail] = hits[index]
    if (typeof inLabel !== 'boolean' || typeof inDetail !== 'boolean')
      throw new Error('invalid domain evidence')
    if (!inLabel && !(technical && inDetail)) continue
    names.push(domain.name)
    weights.push(domain.weight)
    reasons.push('+ ' + domain.label + ' match')
  }
  if (!weights.length) {
    return { names, reasons: ['- No preferred technical-domain evidence'], score: 0, bonus: 0 }
  }
  weights.sort((a, b) => b - a)
  const rest = weights.slice(1).reduce((sum, w) => sum + w, 0)
  const bonus = Math.min(
    profile.multi_domain_bonus_cap,
    rest * profile.multi_domain_points_per_weight,
  )
  return { names, reasons, score: Math.min(100, 80 * weights[0] + bonus), bonus }
}

/** Preferred evidence takes precedence even if a posting lists multiple intakes. */
export function termScore(text, term) {
  const target = term.season.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
  const start = months[term.preferred_start_month - 1]
  const label = term.season.replace(/\b\w/g, (c) => c.toUpperCase()) + ' ' + term.year
  const found = new Set()
  for (const pattern of [
    target + gap + term.year,
    term.year + gap + target,
    start + gap + term.year,
    term.year + gap + start,
    term.year +
      '[-/]' +
      String(term.preferred_start_month).padStart(2, '0') +
      String.raw`(?:[-/]\d{1,2})?`,
  ]) {
    const m = new RegExp('\\b' + pattern + '\\b', 'i').exec(text)
    if (m) found.add(m[0])
  }
  if (found.size)
    return {
      match: 'preferred',
      score: term.preferred_score,
      evidence: [...found],
      reason: '+ ' + label + ' start',
    }
  const explicit = new RegExp(
    '\\b(?:' + [season + gap + year, year + gap + season, month + gap + year].join('|') + ')\\b',
    'gi',
  )
  const evidence = [...new Set(text.match(explicit))]
  if (evidence.length)
    return {
      match: 'mismatch',
      score: term.mismatch_score,
      evidence,
      reason: '- Outside ' + label + ' start term',
    }
  return {
    match: 'unknown',
    score: term.unknown_score,
    evidence,
    reason: '? Start term not stated',
  }
}

export function durationMonths(job) {
  const texts = []
  for (const { key, value } of metadata(job.raw_metadata)) {
    if (key.includes('duration') && scalar(value)) texts.push(scalar(value))
  }
  texts.push(job.title, job.description ?? '')
  for (const text of texts) {
    const n = Number(/\b(\d{1,2})\s*[- ]?months?\b/i.exec(text)?.[1])
    if (n >= 1 && n <= 36) return n
  }
  const range = new RegExp(
    String.raw`\b${month}(?:\s+20\d{2})?\s*(?:-|–|—|to|through|until)\s*${month}(?:\s+20\d{2})?\b`,
    'i',
  )
  for (const text of texts) {
    const m = range.exec(text)
    if (m) return ((months.indexOf(fold(m[2])) - months.indexOf(fold(m[1])) + 12) % 12) + 1
  }
  return null
}

function durationScore(n, config) {
  if (!n) return ['unknown', config.unknown_score, '? Duration not stated']
  const value = config.scores[n]
  if (value === undefined)
    return ['other', config.unlisted_score, `~ ${n}-month duration (not explicitly configured)`]
  if (value >= 0.99) return ['preferred', value, `+ Preferred ${n}-month duration`]
  if (value >= 0.8) return ['acceptable', value, '']
  return ['conditional', value, `- Conditional ${n}-month duration`]
}

function geography(job, status) {
  if (['eligible_canada', 'eligible_remote_canada'].includes(status)) return ['canada', '+ Canada']
  if (['eligible_us_onsite', 'eligible_us_hybrid', 'eligible_remote_us'].includes(status))
    return ['united_states', '~ United States (relocation acceptable)']
  if (
    !job.location ||
    [
      'manual_review_missing',
      'eligible_north_america',
      'eligible_remote_north_america',
      'eligible_remote_unspecified',
      'eligible_worldwide',
    ].includes(status)
  )
    return ['unknown', '? Geography not specific']
  return ['international', '~ International (relocation acceptable)']
}

function arrangement(location, metadata) {
  const text = location + ' ' + metadata
  if (/\bhybrid\b/i.test(text)) return 'hybrid'
  if (/\bremote\b|\bvirtual\b|\bwork from home\b/i.test(text)) return 'remote'
  return location ? 'onsite_or_unspecified' : 'unknown'
}

/** @param {Job} job @param {Profile} profile @param {string} location */
export function preferences(job, profile, location) {
  const detail = scalarText(job.raw_metadata)
  const domain = domains(job, profile)
  const term = termScore([job.title, job.description, detail].join(' '), profile.target_term)
  const n = durationMonths(job)
  const [duration, durationScoreValue, durationReason] = durationScore(n, profile.duration)
  const [geo, geoReason] = geography(job, location)
  const reasons = [term.reason, ...domain.reasons]
  if (durationReason) reasons.push(durationReason)
  reasons.push(geoReason)
  const w = profile.component_weights
  const score =
    w.domains * (domain.score / 100) +
    w.term * term.score +
    w.duration * durationScoreValue +
    w.geography * profile.geography.scores[geo]
  return {
    score: bounded(score * 100),
    term_match: term.match,
    term_evidence: term.evidence,
    duration_months: n,
    duration_match: duration,
    geography_match: geo,
    work_arrangement: arrangement(job.location, detail),
    matched_domain_clusters: domain.names,
    domain_match_score: roundEven(domain.score * 100) / 100,
    multi_domain_bonus: roundEven(domain.bonus * 100) / 100,
    reasons,
    international_work_authorization_required:
      profile.geography.international_work_authorization_required &&
      ['united_states', 'international'].includes(geo),
  }
}

export function blend(role, pref, profile) {
  const score =
    profile.role_relevance_weight * role + profile.candidate_preference_weight * pref.score
  const penalty = pref.term_match === 'mismatch' ? profile.target_term.explicit_mismatch_penalty : 0
  return bounded(score - penalty)
}
