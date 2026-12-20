import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { ordinaryExclusion, rankOrder, relevance, scoreStudent } from './ranking.mjs'
import {
  blend,
  defenseWork,
  durationMonths,
  preferences,
  roundEven,
  termScore,
} from './preferences.mjs'
import { authorization, priority, seasons, signals } from './eligibility.mjs'
import { diagnostics, filterRows } from './diagnostics.mjs'
import { education } from './education.mjs'

const path = new URL('../internal/ping/testdata/profile.jsonl', import.meta.url)
const { want: profile } = JSON.parse(readFileSync(path, 'utf8'))
const hits = {
  decisive: 0,
  contextLabel: 0,
  contextDescription: 0,
  domains: profile.domains.map(() => [false, false]),
}
const role = {
  hits,
  title: 'Software Intern',
  company: 'Acme',
  location: 'Canada',
  departments: [],
  offices: [],
  description: null,
  raw_metadata: {},
}
const clause = (text, kind = 'description') => ({ kind, text, sentence: text })
const unspecified = education([])
const scored = { ...role, raw_metadata: unspecified }

test('hydration priority separates explicit roles, corroborated context and unknown jobs', () => {
  const structured = {
    ...role,
    title: 'Engineering',
    raw_metadata: { posting: [{ job_type: 'Intern' }] },
  }
  const contextual = {
    ...role,
    title: 'Summer Engineering',
    raw_metadata: { timeType: 'Seasonal' },
  }
  assert.equal(signals(structured).rule, 'structured_job_type:intern')
  assert.equal(signals(contextual).rule, 'contextual_title+structured_job_type')
  assert.equal(priority({ ...contextual, raw_metadata: {} }), 6)
  for (const [place, offset] of [
    ['Canada', 0],
    ['', 1],
    ['Berlin, Germany', 2],
  ]) {
    assert.equal(priority({ ...role, location: place }), offset)
    assert.equal(priority({ ...structured, location: place }), offset)
    assert.equal(priority({ ...contextual, location: place }), offset + 3)
  }
  const program = { ...contextual, raw_metadata: { job: { program_name: 'University Program' } } }
  assert.equal(signals(program).rule, 'contextual_title+program_metadata')
})

test('nested authorization evidence uses original provider paths and excludes unrelated data', () => {
  const raw_metadata = {
    ignored: 'some text',
    jobs: [{ 'Visa Sponsorship': false }, { work_authorization: { required: true } }],
    immigration: 'review',
  }
  assert.deepEqual(authorization({ raw_metadata }), {
    'jobs[0].Visa Sponsorship': false,
    'jobs[1].work_authorization': { required: true },
    immigration: 'review',
  })
})

test('seasons use structured fields while the profile term can see the description', () => {
  const job = {
    ...role,
    title: 'Software Intern Summer 2027',
    raw_metadata: {
      content: 'Winter 2025',
      start: '2027-05-01',
      posting: [{ description: 'Spring 2024', start: 'Autumn 2026' }],
    },
  }
  assert.deepEqual(seasons(job), ['Summer 2027', 'Fall 2026', 'May 2027'])
  const outside = termScore('January 2026, Fall 2026, Fall 2026', profile.target_term)
  assert.equal(outside.match, 'mismatch')
  assert.deepEqual(outside.evidence, ['January 2026', 'Fall 2026'])
  const alternatives = termScore(
    '2027 Summer or January 2026, May 2027, Summer 2027',
    profile.target_term,
  )
  assert.equal(alternatives.match, 'preferred')
  assert.deepEqual(alternatives.evidence, ['Summer 2027', '2027 Summer', 'May 2027'])
  assert.equal(termScore('Open calendar', profile.target_term).match, 'unknown')
})

test('explicit durations win over month ranges and wrap across calendar years', () => {
  const job = { ...role, title: 'Intern, October through January' }
  assert.equal(durationMonths(job), 4)
  assert.equal(durationMonths({ ...job, description: '8-month placement' }), 8)
  assert.equal(
    durationMonths({ ...job, raw_metadata: { metadata: [{ term_duration: '12 months' }] } }),
    12,
  )
  assert.equal(durationMonths({ ...role, description: '0 months' }), null)
  assert.equal(durationMonths({ ...role, description: '37 months' }), null)
  const other = preferences({ ...role, title: 'Intern 3 months' }, profile, 'eligible_canada')
  assert.equal(other.duration_match, 'other')
  assert.ok(other.reasons.some((reason) => reason.includes('not explicitly configured')))
})

test('domain evidence in a description needs a technical role label', () => {
  const details = {
    ...role,
    description: 'Machine learning, computer vision and robotics',
    hits: {
      ...hits,
      domains: profile.domains.map((d) => [
        false,
        ['ai_ml', 'robotics', 'edge_ai'].includes(d.name),
      ]),
    },
  }
  const technical = preferences(details, profile, 'eligible_canada')
  assert.ok(technical.matched_domain_clusters.includes('ai_ml'))
  assert.ok(technical.multi_domain_bonus > 0)
  assert.ok(technical.multi_domain_bonus <= profile.multi_domain_bonus_cap)
  const marketing = preferences(
    { ...details, title: 'Marketing Intern' },
    profile,
    'eligible_canada',
  )
  assert.deepEqual(marketing.matched_domain_clusters, [])
  assert.equal(marketing.domain_match_score, 0)
})

test('defense decisions combine distinct contextual signals and preserve exact employer matching', () => {
  assert.equal(defenseWork({ ...role, company: ' Lockheed-Martin ' }, profile), true)
  assert.equal(defenseWork({ ...role, company: 'Lockheed Martinville' }, profile), false)
  assert.equal(defenseWork({ ...role, hits: { ...hits, contextDescription: 1 } }, profile), false)
  assert.equal(defenseWork({ ...role, hits: { ...hits, contextDescription: 2 } }, profile), true)
  assert.equal(defenseWork({ ...role, hits: { ...hits, contextLabel: 1 } }, profile), true)
  assert.equal(defenseWork({ ...role, hits: { ...hits, decisive: 1 } }, profile), true)
})

test('blend subtracts a mismatch penalty before rounding ties to even and clamping', () => {
  assert.deepEqual([0.5, 1.5, 2.5, 3.5, 4.49, 4.51].map(roundEven), [0, 2, 2, 4, 4, 5])
  const equal = { ...profile, role_relevance_weight: 0.5, candidate_preference_weight: 0.5 }
  assert.equal(blend(90, { score: 91, term_match: 'unknown' }, equal), 90)
  assert.equal(blend(93, { score: 90, term_match: 'preferred' }, equal), 92)
  assert.equal(blend(1, { score: 0, term_match: 'mismatch' }, equal), 0)
  assert.equal(
    blend(100, { score: 100, term_match: 'mismatch' }, equal),
    100 - profile.target_term.explicit_mismatch_penalty,
  )
})

test('recency thresholds include the last full day and never use a future date', () => {
  const baseline = scoreStudent(scored, null, null)
  for (const [days, bonus] of [
    [-1, 0],
    [0, 8],
    [14, 8],
    [15, 5],
    [30, 5],
    [31, 2],
    [90, 2],
    [91, 0],
  ]) {
    const result = scoreStudent(scored, null, days)
    assert.equal(result.score, baseline.score + bonus)
    const recency = result.positive_signals.filter((reason) =>
      reason.startsWith('recent_source_date_'),
    )
    assert.equal(recency.length, bonus ? 1 : 0)
  }
})

test('ordinary eligibility is evaluated before a target location can boost the score', () => {
  const job = { ...role, title: 'Principal Engineer' }
  const keywords = 'principal'
  assert.equal(relevance(job, keywords, []).is_relevant, true)
  assert.equal(ordinaryExclusion(job, keywords, ['Boston']), 'location')
  assert.equal(ordinaryExclusion({ ...job, location: '' }, keywords, ['Boston']), '')
  assert.equal(
    ordinaryExclusion({ ...job, title: 'Software Engineer' }, keywords, ['Canada']),
    'keyword',
  )
  assert.equal(ordinaryExclusion({ ...job, location: 'Remote' }, keywords, ['Boston']), 'location')
  assert.equal(ordinaryExclusion(job, '', []), '')
})

test('ordinary and profile ties use different score keys and stable final order', () => {
  const base = {
    relevance_score: 70,
    company: 'a',
    title: 'engineer',
    job_id: '42',
    ranking_score: 70,
    role_relevance_score: 68,
    candidate_preference_score: 74,
    domain_match_score: 10.5,
    domain_priority: 40,
    season_boost: 3,
  }
  const rows = [
    base,
    { ...base, job_id: '41' },
    { ...base, domain_match_score: 10.51 },
    { ...base, season_boost: 8 },
    { ...base, domain_priority: 41 },
    { ...base, company: 'b', role_relevance_score: 69 },
  ]
  assert.deepEqual(rankOrder(rows, { student: false }), [0, 1, 2, 3, 4, 5])
  assert.deepEqual(rankOrder(rows, { student: true }), [4, 3, 1, 0, 2, 5])
  assert.deepEqual(rankOrder(rows, { student: true, profile, limit: 4 }), [5, 2, 1, 0])
  assert.deepEqual(rankOrder([], { student: true, profile }), [])
})

test('strong undergraduate eligibility, contradictory prohibitions and adjacent exceptions', () => {
  const required = clause('PhD students only.')
  const allowed = clause('Undergraduate students may apply.')
  const sufficient = clause('Bachelor degree', 'education')
  const forbidden = clause('Not open to undergraduates.')
  assert.equal(education([sufficient, required]).education_eligibility, 'graduate_only')
  assert.deepEqual(education([required, allowed]), education([allowed]))
  assert.equal(
    education([forbidden, allowed]).education_reason,
    'contradictory_explicit_eligibility',
  )
  const next = 'Candidates from other backgrounds are welcome.'
  const broad = education([{ ...required, next }])
  assert.equal(broad.education_reason, 'graduate_requirement_broadened_by_exception')
  assert.equal(broad.education_evidence, required.sentence + ' ' + next)
})

test('diagnostics merge independently processed sources in input order before limiting samples', () => {
  function source(company) {
    const rows = []
    for (let i = 0; i < 8; i++) {
      for (const title of ['Senior Intern', 'Summer Analyst', 'Software Intern']) {
        const job = { ...role, company, title }
        rows.push({
          job,
          units: title === 'Software Intern' ? [clause("Master's preferred.")] : [],
        })
      }
    }
    return filterRows({ student: true, rows })
  }
  const one = source('Alpha')
  const two = source('Beta')
  const merged = diagnostics([one.summary, two.summary])
  assert.equal(merged.total_normalized_jobs, 48)
  assert.equal(merged.accepted_jobs, 32)
  assert.equal(merged.before_retained_jobs, 32)
  assert.deepEqual(merged.exclusions_by_reason, { seniority: 16 })
  assert.equal(merged.ambiguous_roles_retained.length, 16)
  assert.deepEqual(merged.season_distribution, { unspecified: 32 })
  for (const samples of [
    merged.newly_accepted_examples,
    merged.still_rejected_examples,
    merged.false_positive_review_samples,
  ]) {
    assert.equal(samples.length, 10)
    assert.deepEqual(
      samples.map((row) => row.company),
      [...Array(8).fill('Alpha'), 'Beta', 'Beta'],
    )
  }
  assert.equal(one.summary.still_rejected_examples.length, 8)
})

test('international relocation changes only the geographic gate', () => {
  const job = { ...role, location: 'Munich, Germany' }
  const rows = [
    { job, units: [] },
    { job, units: [clause('PhD students only.')] },
  ]
  const local = filterRows({ student: true, rows })
  assert.deepEqual(
    local.rows.map((row) => row.reason),
    ['location', 'graduate_only'],
  )
  const international = filterRows({ student: true, profile, rows })
  assert.deepEqual(
    international.rows.map((row) => row.reason),
    ['', 'graduate_only'],
  )
  assert.equal(international.summary.graduate_only_roles_removed.length, 1)
})
