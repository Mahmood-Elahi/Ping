import assert from 'node:assert/strict'
import test from 'node:test'
import { frames } from '../browser/protocol.mjs'
import { authorization, signals, seasons } from './eligibility.mjs'
import { csvRows } from './reports.mjs'
import { cell } from './views.mjs'
import { compare, exactInteger, metadata, scalar, scalarText, unique } from './text.mjs'

test('unsafe integer evidence round-trips as a JSON number across split frames', async () => {
  const id = '9007199254740993'
  const input = Buffer.from(
    `{"v":1,"id":"case","op":"score","args":{"visaId":${id},"nested":[{"number":-${id}}]}}\n`,
  )
  const split = input.indexOf(id) + 4
  const [request] = await Array.fromAsync(
    frames([input.subarray(0, split), input.subarray(split)], 1024, exactInteger),
  )
  const { visaId, nested } = request.args
  assert.equal(scalar(visaId), id)
  assert.equal(scalar(nested[0].number), '-' + id)
  assert.equal(JSON.stringify(request) + '\n', input.toString())
  assert.equal(JSON.stringify(authorization({ raw_metadata: request.args })), `{"visaId":${id}}`)
  assert.deepEqual(
    [...metadata(request.args)].map((item) => item.path),
    ['nested', 'nested[0].number', 'visaId'],
  )
  assert.equal(scalarText(request.args), '-' + id + ' ' + id)
})

test('reports render large provider integers without scientific notation or rounding', () => {
  const id = '18446744073709551615'
  const data = JSON.parse(`{"external":${id},"values":[${id},false],"count":3}`, exactInteger)
  assert.equal(cell(data.external), id)
  assert.equal(cell(data.values), id + '; false')
  assert.equal(cell(data.count), 3)
  assert.equal(csvRows(['external', 'values', 'count'], [data], false), `${id},${id}; false,3\r\n`)
})

test('ordinary JSON values retain their types and cannot impersonate raw numbers', () => {
  const input = {
    safe: Number.MAX_SAFE_INTEGER,
    weight: 0.55,
    negative: -12,
    text: '9007199254740993',
    fake: { rawJSON: '9007199254740993' },
    removed: false,
    unknown: null,
  }
  const parsed = JSON.parse(JSON.stringify(input), exactInteger)
  assert.deepEqual(parsed, input)
  assert.equal(scalar(parsed.fake), '')
  assert.equal(cell(parsed.fake), 'rawJSON=' + parsed.fake.rawJSON)
  assert.equal(cell(parsed.removed), false)
  assert.equal(cell(parsed.unknown), '')
})

test('object traversal uses UTF-8 byte order even for integer-like keys and astral characters', () => {
  const raw = {
    2: 'two',
    10: 'ten',
    '😀': { 'Work Authorization': 'required' },
    '\ue000': [{ 'visa-status': 'unknown' }],
  }
  assert.deepEqual(Object.keys(raw).sort(compare), ['10', '2', '\ue000', '😀'])
  const paths = [...metadata(raw)].map(({ path, key }) => [path, key])
  assert.deepEqual(paths, [
    ['10', '10'],
    ['2', '2'],
    ['\ue000', ''],
    ['\ue000[0].visa-status', 'visastatus'],
    ['😀', ''],
    ['😀.Work Authorization', 'workauthorization'],
  ])
  assert.equal(scalarText(raw), 'ten two unknown required')
  assert.deepEqual(authorization({ raw_metadata: raw }), {
    '\ue000[0].visa-status': 'unknown',
    '😀.Work Authorization': 'required',
  })
})

test('nested metadata yields only relevant field values and keeps the first signal spelling', () => {
  const job = {
    title: 'Developer',
    raw_metadata: {
      details: [
        { qualifications: 'Summer 2025', job_type: ['Internship', 'Internship'] },
        { content: 'Fall 2026', term: 'Summer 2027' },
      ],
      responsibilities: 'Winter 2028',
      notes: ['May 2027', 'May 2027'],
    },
  }
  assert.equal(signals(job).rule, 'structured_job_type:internship')
  assert.deepEqual(seasons(job), ['Summer 2027', 'May 2027'])
  assert.match(scalarText(job.raw_metadata), /Winter 2028/)
  assert.doesNotMatch(scalarText(job.raw_metadata, true), /2025|2026|2028/)
  assert.deepEqual(unique(['  Data   Science ', 'data science', '', 'Straße', 'STRASSE']), [
    'Data Science',
    'Straße',
  ])
})
