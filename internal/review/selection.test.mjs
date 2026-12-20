import assert from 'node:assert/strict'
import test from 'node:test'
import { priority } from './eligibility.mjs'
import { select } from './selection.mjs'

function hint(priority, ...brands) {
  return { priority, brands }
}

test('uncapped selection preserves source order including nonstudent rows', () => {
  const rows = [hint(6), hint(3), hint(0), hint(6)]
  assert.deepEqual(select(rows, 4), [0, 1, 2, 3])
  assert.deepEqual(select(rows, 5), [0, 1, 2, 3])
  assert.deepEqual(select([], 0), [])
  assert.deepEqual(select(rows, 0), [])
})

test('a late explicit role beats all contextual roles at the provider bound', () => {
  const input = [
    { title: 'Analyst', location: 'Canada' },
    { title: 'Summer Engineering', location: 'Canada', raw_metadata: { job_type: 'Seasonal' } },
    { title: 'Intern', location: 'Berlin, Germany' },
    { title: 'Developer', location: '', raw_metadata: { job_type: 'Internship' } },
    { title: 'Co-op', location: 'Canada' },
    { title: 'Software Intern', location: 'Remote' },
  ]
  const rows = input.map((job) => hint(priority(job)))
  assert.deepEqual(select(rows, 5), [4, 5, 3, 2, 1])
  assert.deepEqual(select(rows, 1), [4])
})

test('brand backfill counts all exact values on already selected student positions', () => {
  const rows = [
    hint(6, 'alpha'),
    hint(6, 'beta'),
    hint(6, 'beta', 'gamma'),
    hint(6, 'gamma'),
    hint(6, ''),
    hint(0, 'alpha', 'beta'),
    hint(6, 'delta'),
  ]
  assert.deepEqual(select(rows, 2), [5, 2])
  assert.deepEqual(select(rows, 3), [5, 2, 6])
  assert.deepEqual(select(rows, 5), [5, 2, 6, 0, 1])
})

test('a new subsidiary cannot displace a weaker student signal', () => {
  const rows = [hint(6, 'child'), hint(5, 'parent'), hint(1, 'parent'), hint(3, 'parent')]
  assert.deepEqual(select(rows, 3), [2, 3, 1])
})

test('unattributed results and duplicate brands keep provider order after backfill', () => {
  const rows = [
    hint(6),
    { priority: 6, brands: null },
    hint(6, 'one', 'two'),
    hint(6, 'one'),
    hint(6, 'two'),
    hint(6, 'three'),
  ]
  assert.deepEqual(select(rows, 5), [2, 5, 0, 1, 3])
  assert.deepEqual(
    select(
      rows.map(() => hint(6)),
      3,
    ),
    [0, 1, 2],
  )
})

test('the detail budget is applied to the selected list, including the last transport batch', () => {
  const rows = Array.from({ length: 520 }, () => hint(6))
  rows[100] = hint(2)
  rows[512] = hint(0)
  rows[519] = hint(0)
  const retained = select(rows, 300)
  const details = select(
    retained.map((i) => rows[i]),
    20,
  ).map((i) => retained[i])
  assert.deepEqual(details.slice(0, 3), [512, 519, 100])
  assert.deepEqual(
    details.slice(3),
    Array.from({ length: 17 }, (_, i) => i),
  )
  assert.equal(new Set(retained).size, 300)
  assert.equal(new Set(details).size, 20)
})

test('missing or invalid groups cannot masquerade as an explicit student role', () => {
  for (const value of [undefined, -1, 7, 1.5, '0', false]) {
    assert.throws(() => select([hint(value), hint(0)], 1), /priority/)
  }
  for (const limit of [-1, 1.1, null, '2']) assert.throws(() => select([hint(0)], limit), /limit/)
})
