/**
 * Validate the ordered candidate profile emitted by Go's YAML decoder.
 * Normalize strings once before any scan or ranking attempt.
 * @typedef {import('./preferences.mjs').Profile} Profile
 */

function requireScore(value, name) {
  if (!Number.isFinite(value) || value < 0 || value > 1) throw new Error('invalid ' + name)
}

function requiredList(list, name) {
  if (!Array.isArray(list) || !list.length) throw new Error('empty ' + name)
  return list.map((item) => {
    if (typeof item !== 'string' || !item.trim()) throw new Error('invalid ' + name)
    return item.trim()
  })
}

function targetTerm(term) {
  if (
    !Number.isInteger(term.year) ||
    term.year < 2000 ||
    !term.season ||
    !Number.isInteger(term.preferred_start_month) ||
    term.preferred_start_month < 1 ||
    term.preferred_start_month > 12 ||
    !Number.isInteger(term.explicit_mismatch_penalty) ||
    term.explicit_mismatch_penalty < 0
  ) {
    throw new Error('invalid target_term')
  }
  for (const field of ['preferred_score', 'unknown_score', 'mismatch_score']) {
    requireScore(term[field], 'target_term')
  }
}

function duration(config) {
  requireScore(config.unknown_score, 'duration scores')
  requireScore(config.unlisted_score, 'duration scores')
  const entries = Object.entries(config.scores ?? {})
  if (!entries.length) throw new Error('empty duration scores')
  for (const [months, score] of entries) {
    if (!/^[1-9]\d*$/.test(months)) throw new Error('invalid duration months')
    requireScore(score, 'duration score')
  }
}

function geography(config) {
  const scores = config.scores ?? {}
  for (const region of ['canada', 'united_states', 'international', 'unknown']) {
    if (!Object.hasOwn(scores, region)) throw new Error('missing geography score')
  }
  for (const value of Object.values(scores)) requireScore(value, 'geography score')
  return {
    ...config,
    acceptable: requiredList(config.acceptable, 'geography list'),
    preferred: requiredList(config.preferred, 'geography list'),
  }
}

function domains(clusters) {
  if (!Array.isArray(clusters) || !clusters.length) throw new Error('missing domains')
  const seen = new Set()
  return clusters.map((cluster) => {
    if (!cluster.name || seen.has(cluster.name)) throw new Error('invalid or duplicate domain')
    seen.add(cluster.name)
    requireScore(cluster.weight, 'domain weight')
    return { ...cluster, patterns: requiredList(cluster.patterns, 'domain') }
  })
}

function defense(config) {
  return {
    company_names: requiredList(config.company_names, 'defense companies'),
    decisive_work_patterns: requiredList(config.decisive_work_patterns, 'decisive work'),
    context_work_patterns: requiredList(config.context_work_patterns, 'context work'),
  }
}

function weights(scores, names, section) {
  let sum = 0
  for (const name of names) {
    const score = scores?.[name]
    requireScore(score, section)
    sum += score
  }
  if (Math.abs(sum - 1) > 1e-9) throw new Error(section + ' weights must sum to one')
}

/** @returns {Profile} Validated profile in the historical ranking format. */
export function normalizeProfile({ profile, scoring }) {
  targetTerm(profile.target_term)
  duration(profile.duration)
  if (!profile.work_arrangement) throw new Error('missing work_arrangement')
  const {
    component_weights,
    ranking_blend,
    multi_domain_points_per_weight: multi,
    multi_domain_bonus_cap: cap,
  } = scoring
  if (!Number.isFinite(multi) || multi < 0 || !Number.isFinite(cap) || cap < 0 || cap > 100) {
    throw new Error('invalid multi-domain scoring')
  }
  weights(component_weights, ['domains', 'term', 'duration', 'geography'], 'component')
  if (Object.keys(component_weights).length !== 4) throw new Error('invalid component weights')
  weights(ranking_blend, ['role_relevance', 'candidate_preference'], 'ranking_blend')
  return {
    ...profile,
    geography: geography(profile.geography),
    domains: domains(profile.domains),
    defense: defense(profile.defense),
    component_weights,
    role_relevance_weight: ranking_blend.role_relevance,
    candidate_preference_weight: ranking_blend.candidate_preference,
    multi_domain_points_per_weight: multi,
    multi_domain_bonus_cap: cap,
  }
}
