import { test } from 'node:test'
import assert from 'node:assert/strict'
import { project, render } from './ci-report.mjs'

const roster = { ACME: 'workday', 'Example Québec': 'eightfold' }
const company = { v: 1, type: 'company', name: 'ACME', status: 'failed', extra: 'private' }
const failure = {
  v: 1,
  type: 'source_failure',
  name: 'ACME',
  evidence: { adapter: 'workday', stage: 'listing', detail: 'http_failure', http: 'private' },
}
const line = (value) => JSON.stringify(value) + '\n'

test('valid rows survive torn input and unknown values stay private', async () => {
  const rows = [
    roster,
    company,
    { ...company, name: 'private' },
    { type: 'stage', v: 1, stage: 'private', status: 'started' },
    failure,
  ]
    .map(line)
    .join('')
  for (const tail of ['', 'private\n', 'private'.repeat(1000)]) {
    const output = []
    const result = render([Buffer.from(rows + tail)], (text) => output.push(text))
    if (tail) await assert.rejects(result)
    else await result
    assert.deepEqual(output, [
      'Ping report: Company "ACME" failed fetched=0 retained=0\n',
      'Ping report: Source failure "ACME" workday listing http_failure\n',
    ])
  }
})

test('the CI renderer binds company names and evidence to the exact adapter', () => {
  for (const name of [
    'acme',
    'constructor',
    '__proto__',
    'ACME\n',
    '::error::',
    '##[command]',
    '\u202eACME',
  ]) {
    assert.equal(project({ ...company, name }, roster), undefined)
  }
  for (const change of [{ adapter: 'ashby' }, { stage: 'internal' }, { detail: 'private' }]) {
    assert.equal(
      project({ ...failure, evidence: { ...failure.evidence, ...change } }, roster),
      undefined,
    )
  }
  for (const name of ['::notice::', '##[warning]', 'fake\nname']) {
    assert.equal(project({ ...company, name }, { [name]: 'workday' }), undefined)
  }
})

test('public counts reject malformed types and impossible totals', () => {
  const ranking = { v: 1, type: 'ranking_summary', final_ranked_jobs: 5 }
  assert.equal(project(ranking, roster), 'Ping report: Ranked jobs 5')
  for (const value of [-1, 20_000_001, 1.1, '5', true]) {
    assert.throws(() => project({ ...ranking, final_ranked_jobs: value }, roster), /invalid report/)
  }
  assert.equal(project({ ...company, jobs_retained: 2, jobs_fetched: 1 }, roster), undefined)
  const event = {
    v: 1,
    type: 'authoritative_coverage',
    authoritative_sources: 2,
    configured_sources: 3,
  }
  assert.equal(project(event, roster), 'Ping report: Authoritative sources 2/3')
  assert.equal(project({ ...event, configured_sources: 1 }, roster), undefined)
})

test('Eightfold terminals may claim absence only for complete evidence', async () => {
  const event = {
    v: 1,
    type: 'eightfold_terminal',
    name: 'Example Québec',
    coverage: 'complete',
    restarted: true,
    absence_authority: true,
  }
  const bytes = Buffer.from(line(roster) + line(event))
  const chunks = Array.from(bytes, (b) => Buffer.of(b))
  const output = []
  await render(chunks, (text) => output.push(text))
  assert.deepEqual(output, [
    'Ping report: Eightfold terminal "Example Québec" complete restarted=true absence=true\n',
  ])
  assert.equal(project({ ...event, coverage: 'incomplete' }, roster), undefined)
  assert.equal(project({ ...event, name: 'ACME' }, roster), undefined)
  assert.throws(() => project({ ...event, absence_authority: 'true' }, roster))
})

test('stages and report bounds are enforced even when a record spans chunks', async () => {
  const stage = { v: 1, type: 'stage', stage: 'job_ranking', status: 'started' }
  assert.equal(project(stage, roster), 'Ping report: Stage job_ranking started')
  assert.equal(project({ ...stage, status: 'other' }, roster), undefined)
  const prefix = Buffer.from(line(roster))
  for (const data of [
    '',
    line(stage).repeat(2049),
    ' '.repeat(4096) + line(stage),
    line({ v: 2 }),
    line({ v: 1, evidence: [] }),
  ]) {
    await assert.rejects(render([prefix, Buffer.from(data)], () => {}))
  }
  const output = []
  await render([prefix, Buffer.from(line(stage).repeat(2048).trimEnd())], (text) =>
    output.push(text),
  )
  assert.equal(output.length, 2048)
})
