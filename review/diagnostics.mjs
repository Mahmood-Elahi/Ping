import { exclude, newlyAccepted, seasons, studentLocation } from './eligibility.mjs'
import { ordinaryExclusion } from './ranking.mjs'
import { unique } from './text.mjs'

const distributions = [
  'exclusions_by_reason',
  'newly_accepted_jobs_by_matching_rule',
  'location_distribution',
  'title_signal_distribution',
  'season_distribution',
]
const examples = [
  'newly_accepted_examples',
  'still_rejected_examples',
  'false_positive_review_samples',
]
const educationRows = ['graduate_only_roles_removed', 'ambiguous_roles_retained']

function empty() {
  return {
    total_normalized_jobs: 0,
    before_retained_jobs: 0,
    accepted_jobs: 0,
    after_retained_jobs: 0,
    ...Object.fromEntries(distributions.map((key) => [key, {}])),
    ...Object.fromEntries([...examples, ...educationRows].map((key) => [key, []])),
  }
}
const add = (counts, key, n = 1) => {
  counts[key] = (counts[key] ?? 0) + n
}
function sample(rows, example) {
  if (rows.length < 10) rows.push(example)
}

/** Keep registry order when combining concurrent sources and transport batches. */
export function diagnostics(parts) {
  const all = empty()
  for (const part of parts ?? []) {
    for (const key of [
      'total_normalized_jobs',
      'before_retained_jobs',
      'accepted_jobs',
      'after_retained_jobs',
    ])
      all[key] += part[key]
    for (const key of distributions) {
      for (const [label, count] of Object.entries(part[key])) add(all[key], label, count)
    }
    for (const key of examples) {
      for (const row of part[key]) sample(all[key], row)
    }
    for (const key of educationRows) for (const row of part[key]) all[key].push(row)
  }
  return all
}

/** Count all decisions before Go enforces source output caps. */
export function filterRows({ rows, profile, student, keywords, locations }) {
  const summary = empty()
  const international =
    profile?.geography.willing_to_relocate && profile.geography.acceptable.includes('international')
  const decisions = rows.map(({ job, units }) => {
    if (!student) return { reason: ordinaryExclusion(job, keywords, locations) }
    summary.total_normalized_jobs++
    const { reason, annotation, signal } = exclude(job, units, profile)
    const location = studentLocation(job)
    const local = international || location !== 'excluded_other_location'
    const decision = { reason: reason || (!local ? 'location' : ''), annotation }
    const { company, title, location: place } = job
    const example = { company, title, location: place }
    if (annotation) {
      const {
        education_eligibility: eligibility,
        education_evidence: evidence,
        education_reason,
      } = annotation
      const record = {
        ...example,
        education_eligibility: eligibility,
        education_evidence: evidence,
        education_reason,
      }
      if (eligibility === 'graduate_only') summary.graduate_only_roles_removed.push(record)
      if (local) {
        summary.before_retained_jobs++
        if (eligibility === 'ambiguous') summary.ambiguous_roles_retained.push(record)
        if (
          eligibility === 'ambiguous' ||
          (eligibility === 'undergraduate_allowed' &&
            /\b(?:graduate|master|ph\.?\s?d|doctoral|mba|j\.?d\.?|m\.?d\.?)\b/i.test(evidence))
        ) {
          sample(summary.false_positive_review_samples, record)
        }
      }
    }
    if (decision.reason) {
      add(summary.exclusions_by_reason, decision.reason)
      sample(summary.still_rejected_examples, { ...example, rule: decision.reason })
      return decision
    }
    summary.accepted_jobs++
    summary.after_retained_jobs++
    add(summary.location_distribution, location)
    for (const name of unique([...signal.strong, ...signal.contextual, ...signal.structured]))
      add(summary.title_signal_distribution, name)
    const terms = seasons(job)
    for (const term of terms.length ? terms : ['unspecified'])
      add(summary.season_distribution, term)
    const rule = newlyAccepted(job, signal, location)
    if (rule) {
      add(summary.newly_accepted_jobs_by_matching_rule, rule)
      sample(summary.newly_accepted_examples, { ...example, rule })
    }
    return decision
  })
  return { rows: decisions, summary }
}
