import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { normalizeProfile } from './profile.mjs'
import { preferences, defenseWork } from './preferences.mjs'

const path = new URL('../internal/ping/testdata/profile.jsonl', import.meta.url)
const { want } = JSON.parse(readFileSync(path, 'utf8'))

function candidate() {
  const {
    component_weights,
    role_relevance_weight,
    candidate_preference_weight,
    multi_domain_points_per_weight,
    multi_domain_bonus_cap,
    ...profile
  } = structuredClone(want)
  return {
    profile,
    scoring: {
      component_weights,
      ranking_blend: {
        role_relevance: role_relevance_weight,
        candidate_preference: candidate_preference_weight,
      },
      multi_domain_points_per_weight,
      multi_domain_bonus_cap,
    },
  }
}

test('ordered profile round-trips the unchanged golden configuration', () => {
  const raw = candidate()
  assert.deepEqual(normalizeProfile(raw), want)
  assert.deepEqual(raw, candidate())
})

test('normalization trims list entries and preserves explanation order across weights', () => {
  const raw = candidate()
  raw.profile.domains = [
    { name: 'light', label: 'First', weight: 0.25, patterns: ['  engineer  '] },
    { name: 'heavy', label: 'Second', weight: 1, patterns: ['Software'] },
  ]
  raw.profile.geography.acceptable = [' Canada ', ' international ']
  raw.profile.defense.company_names = [' Excluded ']
  const result = normalizeProfile(raw)
  assert.deepEqual(result.geography.acceptable, ['Canada', 'international'])
  assert.deepEqual(result.domains[0].patterns, ['engineer'])
  assert.ok(defenseWork({ company: 'Excluded' }, result))
  const job = {
    title: 'Software Engineer',
    hits: {
      domains: [
        [true, false],
        [true, false],
      ],
    },
    description: '',
    location: 'Canada',
    company: 'Example',
  }
  const score = preferences(job, result, 'eligible_canada')
  assert.deepEqual(score.matched_domain_clusters, ['light', 'heavy'])
  assert.ok(score.reasons.indexOf('+ First match') < score.reasons.indexOf('+ Second match'))
  assert.equal(
    score.domain_match_score,
    80 + Math.min(result.multi_domain_bonus_cap, 0.25 * result.multi_domain_points_per_weight),
  )
})

test('domain identity, ordered patterns and defense markers must be usable', () => {
  for (const edit of [
    (p) => (p.domains = []),
    (p) => p.domains.push(p.domains[0]),
    (p) => (p.domains[0].name = ''),
    (p) => (p.domains[0].weight = 1.01),
    (p) => (p.domains[0].patterns = [' ']),
    (p) => (p.domains[0].patterns = []),
    (p) => (p.defense.company_names = [null]),
    (p) => (p.defense.context_work_patterns = ['  ']),
    (p) => (p.defense.decisive_work_patterns = []),
  ]) {
    const raw = candidate()
    edit(raw.profile)
    assert.throws(
      () => normalizeProfile(raw),
      (error) => !error.message.includes('private-input'),
    )
  }
})

test('invalid term, duration and geography settings cannot silently fall back to unknown', () => {
  for (const edit of [
    (p) => (p.target_term.year = 1999),
    (p) => (p.target_term.preferred_start_month = 0),
    (p) => (p.target_term.explicit_mismatch_penalty = -1),
    (p) => (p.target_term.unknown_score = Number.NaN),
    (p) => (p.duration.scores = {}),
    (p) => (p.duration.scores = { 1.5: 0.8 }),
    (p) => (p.duration.scores[1] = Infinity),
    (p) => (p.duration.unlisted_score = -1),
    (p) => (p.geography.preferred = ['  ']),
    (p) => (p.geography.acceptable = null),
    (p) => delete p.geography.scores.unknown,
    (p) => (p.geography.scores.other = 1.2),
    (p) => (p.work_arrangement = null),
  ]) {
    const input = candidate()
    edit(input.profile)
    assert.throws(() => normalizeProfile(input))
  }
})

test('component weights and ranking blend are checked independently', () => {
  for (const edit of [
    (s) => (s.component_weights.other = 0),
    (s) => delete s.component_weights.geography,
    (s) => (s.component_weights.term += 1e-6),
    (s) => (s.ranking_blend.role_relevance = 0),
    (s) => (s.ranking_blend.candidate_preference = Infinity),
    (s) => (s.multi_domain_points_per_weight = -1),
    (s) => (s.multi_domain_bonus_cap = 101),
  ]) {
    const raw = candidate()
    edit(raw.scoring)
    assert.throws(() => normalizeProfile(raw))
  }
  const raw = candidate()
  raw.scoring.component_weights.term += 1e-12
  assert.doesNotThrow(() => normalizeProfile(raw))
})

test('zero and one remain valid component weights and bonuses can be disabled', () => {
  const raw = candidate()
  raw.scoring.component_weights = { domains: 1, term: 0, duration: 0, geography: 0 }
  raw.scoring.multi_domain_bonus_cap = 0
  raw.scoring.ranking_blend = { role_relevance: 0, candidate_preference: 1 }
  const config = normalizeProfile(raw)
  assert.equal(config.multi_domain_bonus_cap, 0)
  assert.equal(config.candidate_preference_weight, 1)
  assert.equal(config.role_relevance_weight, 0)
  assert.deepEqual(config.component_weights, raw.scoring.component_weights)
})
