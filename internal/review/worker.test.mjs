import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import test from 'node:test'
import { frames } from '../browser/protocol.mjs'
import { managed } from './views.mjs'

function frame(id, op, args = {}) {
  return JSON.stringify({ v: 1, id, op, args }) + '\n'
}

/** Exchange whole JSONL streams with a real child and an empty environment. */
function exchange(input, status = 0) {
  const child = spawnSync(process.execPath, ['internal/review/worker.mjs'], {
    input,
    encoding: 'utf8',
    env: {},
    timeout: 10_000,
    maxBuffer: 20 * 1024 * 1024,
  })
  assert.ifError(child.error)
  assert.equal(child.status, status, child.stderr)
  assert.doesNotMatch(child.stderr, /private-input/)
  if (!child.stdout) return []
  assert.ok(child.stdout.endsWith('\n'))
  return child.stdout.trimEnd().split('\n').map(JSON.parse)
}

function request(...entries) {
  const replies = exchange(entries.map(([op, args], i) => frame('r_' + i, op, args)).join(''))
  assert.equal(replies.length, entries.length)
  return replies.map(({ id, v, type, ok, requests, actions, status, data, error }, i) => {
    assert.equal(v, 1)
    assert.equal(id, 'r_' + i)
    assert.equal(type, 'result')
    assert.equal(requests, 0)
    assert.equal(actions, 0)
    assert.equal(status, 0)
    assert.equal(ok, !error)
    if (error) {
      assert.equal(data, undefined)
      assert.equal(error.phase, 'input')
      return error.code
    }
    return data
  })
}

test('shared parser accepts split UTF-8 and multiple requests per chunk', async () => {
  const input = Buffer.from(frame('a', 'profile', { text: 'Québec' }) + frame('b', 'order'))
  const split = input.indexOf(0xc3) + 1
  const rows = await Array.fromAsync(frames([input.subarray(0, split), input.subarray(split)]))
  assert.deepEqual(
    rows.map((row) => row.id),
    ['a', 'b'],
  )
  assert.equal(rows[0].args.text, 'Québec')
})

test('a bad second frame terminates the stream after the first result', () => {
  const first = frame('ok', 'order', { rows: [] })
  for (const invalid of [
    '\n',
    frame('bad id', 'priority'),
    frame('x', 'bad/op'),
    frame('a'.repeat(97), 'priority'),
    '{"v":2,"id":"request","op":"order"}\n',
    '{"v":1,"id":"request","op":"order"}',
    Buffer.from([0xff, 0x0a]),
  ]) {
    const input = Buffer.concat([Buffer.from(first), Buffer.from(invalid)])
    const results = exchange(input, 2)
    assert.equal(results.length, 1)
    assert.equal(results[0].id, 'ok')
    assert.deepEqual(results[0].data, { indices: [] })
  }
})

test('review accepts large batches without raising the browser limit', async () => {
  const text = 'é'.repeat(525000)
  const args = { headers: ['title'], rows: [{ title: text }] }
  const input = Buffer.from(frame('large', 'ranked_csv', args))
  await assert.rejects(Array.fromAsync(frames([input])))
  const [csv] = request(['ranked_csv', args])
  assert.equal(csv.rows[0], text + '\r\n')
  const oversized = Buffer.alloc(16 * 1024 * 1024 + 2, 0x20)
  oversized[oversized.length - 1] = 10
  assert.deepEqual(exchange(oversized, 2), [])
})

test('review rejects browser commands and out-of-sequence replies without echoing input', () => {
  const args = { session: 'private-input' }
  const results = request(
    ['render', args],
    ['linkedin_open', args],
    ['sheet_reply', args],
    ['local_stats'],
    ['order', { rows: [] }],
  )
  assert.deepEqual(results, [
    'invalid_request',
    'invalid_request',
    'invalid_request',
    'invalid_request',
    { indices: [] },
  ])
})

const job = {
  company: 'Example',
  title: 'Software Intern',
  location: 'Calgary, Canada',
  job_id: '9007199254740993',
  raw_metadata: {},
  source: 'fixture',
}
const row = { job, sections: [{ key: 'title', lines: [job.title] }] }

test('education follows the current posting when prior graduate evidence is stale', () => {
  const stale = { ...job, raw_metadata: { exclusion_reason: 'graduate_only' } }
  const grad = { key: 'description', lines: ['PhD students only.'] }
  const rows = [
    { ...row, job: stale },
    { job, sections: [grad] },
  ]
  const [filtered, scored, summary] = request(
    ['filter', { rows, student: true }],
    ['score', { rows, student: true }],
    ['diagnostics', { parts: [] }],
  )
  assert.equal(filtered.rows[0].reason, '')
  assert.equal(filtered.rows[1].reason, 'graduate_only')
  assert.equal(filtered.summary.accepted_jobs, 1)
  assert.equal(filtered.summary.graduate_only_roles_removed.length, 1)
  assert.equal(scored.rows[0].education_eligibility, 'not_stated')
  assert.equal(scored.rows[1].annotation.exclusion_reason, 'graduate_only')
  assert.ok(!Object.hasOwn(scored.rows[0], 'job_id'))
  assert.equal(summary.total_normalized_jobs, 0)
})

test('ranking and CSV frames remain independent of earlier rows', () => {
  const rows = ['é', 'z', 'a'].map((company) => ({
    company,
    title: 'Engineer',
    relevance_score: 75,
  }))
  const [limited, all, csv, empty] = request(
    ['order', { rows, limit: 1 }],
    ['order', { rows }],
    ['ranked_csv', { headers: ['company', 'title'], rows }],
    ['ranked_csv', { headers: ['company'], rows: [] }],
  )
  assert.deepEqual(limited.indices, [2])
  assert.deepEqual(all.indices, [2, 1, 0])
  assert.deepEqual(csv.rows, ['é,Engineer\r\n', 'z,Engineer\r\n', 'a,Engineer\r\n'])
  assert.deepEqual(empty.rows, [])
})

const publication = { roster: [], latest: {}, statuses: {}, coverage: {} }
const metadata = {
  sheets: managed.map((title, sheetId) => ({
    properties: { sheetId, title, gridProperties: { rowCount: 100, columnCount: 120 } },
  })),
}

test('managed protections abort a publication before the first clear', () => {
  const protectedSheets = structuredClone(metadata)
  protectedSheets.sheets.at(-1).protectedRanges = [{ protectedRangeId: 1 }]
  const [start, reply] = request(['publish', publication], ['sheet_reply', protectedSheets])
  assert.deepEqual(start, { done: false, value: { op: 'read sheet protections' } })
  assert.equal(reply, 'protected')
})

test('separate sheet batches produce one ordered publication with a final status acknowledgement', () => {
  const rows = ['one', 'two'].map((title) => ({ ...job, title, industry: managed[2], score: 50 }))
  const entries = [
    ...rows.map((row) => ['sheet_jobs', { rows: [row] }]),
    ['publish', publication],
    ['sheet_reply', metadata],
  ]
  for (let i = 0; i < managed.length * 2 + 2; i++) entries.push(['sheet_reply', {}])
  const [batch1, batch2, start, ...steps] = request(...entries)
  assert.deepEqual(batch1, { rows: [true] })
  assert.deepEqual(batch2, batch1)
  assert.equal(start.done, false)
  for (const [i, title] of managed.entries()) {
    assert.equal(steps[i * 2].value.op, 'clear ' + title)
    assert.equal(steps[i * 2 + 1].value.op, 'write ' + title)
  }
  const active = steps[3].value.input.data[0].values
  assert.equal(active.length, 3)
  assert.ok(active[1].includes('one'))
  assert.ok(active[2].includes('two'))
  assert.equal(steps.at(-3).value.op, 'format sheets')
  assert.equal(steps.at(-2).value.op, 'write System Status')
  assert.deepEqual(steps.at(-1), {
    done: true,
    value: { new_jobs: 0, active_jobs: 2, companies: 0 },
  })
})

test('local storage remains private to a single worker connection', () => {
  const open = ['local_open', { path: ':memory:' }]
  const save = [
    'local_save',
    { row: { ...job, url: 'https://example.invalid/1' }, now: '2026-01-01' },
  ]
  const exists = ['local_exists', { url: save[1].row.url }]
  const result = request(
    open,
    exists,
    save,
    exists,
    save,
    ['local_save', { row: { title: 'private-input' } }],
    ['local_stats'],
    open,
  )
  assert.deepEqual(result.slice(0, 6), [
    {},
    { exists: false },
    { added: true },
    { exists: true },
    { added: false },
    { failed: true },
  ])
  assert.equal(result[6].total_jobs, 1)
  assert.equal(result[7], 'invalid_request')
  assert.deepEqual(request(open, exists), [{}, { exists: false }])
})

test('publication cannot share a session with a local connection or review pass', () => {
  const begin = ['publish', publication]
  const open = ['local_open', { path: ':memory:' }]
  const order = ['order', { rows: [] }]
  const [opened, denied, stats] = request(open, begin, ['local_stats'])
  assert.deepEqual(opened, {})
  assert.equal(denied, 'invalid_request')
  assert.equal(stats.total_jobs, 0)
  const [ordered, planning, storage] = request(order, begin, open)
  assert.deepEqual(ordered, { indices: [] })
  assert.equal(planning, 'invalid_request')
  assert.equal(storage, 'invalid_request')
})

test('a failed metadata check cannot be acknowledged again or turned into a clear', () => {
  const [first, invalid, retry, again] = request(
    ['publish', publication],
    ['sheet_reply', { sheets: [] }],
    ['sheet_reply', metadata],
    ['publish', publication],
  )
  assert.equal(first.value.op, 'read sheet protections')
  assert.deepEqual([invalid, retry, again], Array(3).fill('invalid_request'))
})

test('invalid batch sizes fail before any local review or worksheet projection', () => {
  const rows = Array(257).fill(row)
  for (const op of ['filter', 'priority', 'score', 'ranked_csv', 'sheet_jobs']) {
    const [reply] = request([op, { student: true, rows }])
    assert.equal(reply, 'invalid_request', op)
  }
})

test('one review stream filters batches, preserves sample order, and scores only accepted jobs', () => {
  const first = Array.from({ length: 256 }, (_, i) => ({
    ...row,
    job: { ...job, title: 'Senior Software Engineer', company: 'First ' + i },
  }))
  const second = [row, { ...row, job: { ...job, location: 'Berlin, Germany' } }]
  const [a, b] = request(
    ['filter', { rows: first, student: true }],
    ['filter', { rows: second, student: true }],
  )
  assert.ok(a.rows.every((item) => item.reason === 'seniority'))
  assert.deepEqual(
    b.rows.map((item) => item.reason),
    ['', 'location'],
  )
  const [summary, scored] = request(
    ['diagnostics', { parts: [a.summary, b.summary] }],
    ['score', { student: true, rows: second.filter((_, i) => !b.rows[i].reason) }],
  )
  assert.deepEqual(summary.exclusions_by_reason, { seniority: 256, location: 1 })
  assert.equal(summary.total_normalized_jobs, 258)
  assert.equal(summary.accepted_jobs, 1)
  assert.equal(summary.still_rejected_examples.length, 10)
  assert.equal(summary.still_rejected_examples.at(-1).company, 'First 9')
  assert.equal(scored.rows.length, 1)
  assert.equal(scored.rows[0].matching_rule, 'strong_title:intern')
})

test('the worker accepts distinct role and contextual evidence and rejects incomplete evidence', () => {
  const profile = {
    defense: { company_names: [] },
    domains: [{ name: 'ai', label: 'AI', weight: 1 }],
    target_term: {
      season: 'summer',
      year: 2027,
      preferred_start_month: 5,
      unknown_score: 0.5,
      explicit_mismatch_penalty: 0,
    },
    duration: { scores: { 4: 1 }, unknown_score: 0.5 },
    geography: { scores: { canada: 1 }, international_work_authorization_required: false },
    component_weights: { domains: 1, geography: 0, term: 0, duration: 0 },
    multi_domain_bonus_cap: 10,
    multi_domain_points_per_weight: 10,
    role_relevance_weight: 0,
    candidate_preference_weight: 1,
  }
  const hits = { decisive: 0, contextLabel: 0, contextDescription: 0, domains: [[false, true]] }
  const score = (changes) => [
    'score',
    { student: true, profile, rows: [{ ...row, job: { ...job, hits: { ...hits, ...changes } } }] },
  ]
  const [accepted, excluded, missing, invalid] = request(
    score({}),
    score({ contextDescription: 2 }),
    score({ domains: [] }),
    score({ contextLabel: -1 }),
  )
  assert.equal(accepted.rows[0].ranking_score, 80)
  assert.deepEqual(accepted.rows[0].matched_domain_clusters, ['ai'])
  assert.deepEqual(excluded.rows, [{ excluded: true }])
  assert.equal(missing, 'invalid_request')
  assert.equal(invalid, 'invalid_request')
})
