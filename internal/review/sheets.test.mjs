import test from 'node:test'
import assert from 'node:assert/strict'
import { publish, writeRows } from './sheets.mjs'
import { activeJobs, companies, industries, managed, newJobs, project, status } from './views.mjs'

const tech = industries[0]
const hardware = industries[1]
const first = {
  company: 'Alpha',
  industry: tech,
  title: 'Software Intern',
  relevance_score: 90,
  first_seen_at: '2026-10-02T12:00:00Z',
  seen_micros: 1790942400000000,
  recently_discovered: true,
  positive_signals: ['intern', 'software'],
}
const data = {
  jobs: [first],
  roster: [
    { name: 'Alpha', industry: tech, platform: 'greenhouse' },
    { name: 'Beta', industry: hardware, platform: 'ashby', enabled: false },
  ],
  statuses: { Beta: 'manual_review_required', Alpha: 'fetched' },
  coverage: { mapped_child_brands_covered: 1, total_original_companies_covered: 4 },
  latest: {
    success: true,
    companies_checked: 1,
    diagnostics: { scan_success: true, publication_status: 'publishing' },
  },
}

function sheet(title, sheetId) {
  return { properties: { title, sheetId, gridProperties: { rowCount: 200, columnCount: 20 } } }
}
const metadata = () => ({ sheets: managed.map(sheet) })
const application = { ...sheet('Applications', 99), protectedRanges: [{ protectedRangeId: 5 }] }

test('industry views are disjoint projections of the active ranking', () => {
  const second = {
    ...first,
    company: 'Beta',
    industry: hardware,
    title: 'Systems',
    recently_discovered: false,
  }
  const third = { ...first, relevance_score: 50, title: 'Display only', discovery_only: true }
  const closed = { ...first, title: 'Closed', status: 'closed' }
  const tabs = project({ ...data, jobs: [second, closed, third, first] })
  assert.deepEqual(Object.keys(tabs), managed)
  assert.ok(!Object.hasOwn(tabs, 'Applications'))
  assert.deepEqual(
    tabs[activeJobs].slice(1).map((row) => row[1]),
    ['Alpha', 'Beta'],
  )
  assert.deepEqual(tabs[tech].slice(1), [tabs[activeJobs][1]])
  assert.deepEqual(tabs[hardware].slice(1), [tabs[activeJobs][2]])
  for (const name of industries.slice(2)) assert.equal(tabs[name].length, 1)
  assert.deepEqual(
    tabs[newJobs].slice(1).map((row) => row[2]),
    ['Software Intern', 'Display only'],
  )
  assert.deepEqual(tabs[companies][2].slice(0, 4), [
    'Beta',
    'ashby',
    'no',
    'manual_review_required',
  ])
  assert.equal(tabs[status][3][1], 'publishing')
})

test('newly posted and discovered are separate, including same-day display and unknown dates', () => {
  const posting = { ...first, source_posted_at: '2026-10-01T00:00:00Z', freshness_band: 'new' }
  const jobs = [
    { ...posting, posting_date_basis: 'relative' },
    { ...posting, recently_discovered: false, first_seen_basis: 'audit_reference_time' },
    { ...first, first_seen_at: '', freshness_band: 'new' },
    { ...first, recently_discovered: false },
  ]
  const tabs = project({ ...data, jobs })
  assert.deepEqual(
    tabs[newJobs].slice(1).map((row) => row.slice(8)),
    [
      ['Newly Posted / Recently Discovered', 'Approx. 2026-10-01', '2026-10-02'],
      ['Newly Posted', '2026-10-01', ''],
      ['Recently Discovered', '', ''],
    ],
  )
  assert.equal(tabs[activeJobs][3][4], 'Posting Date Unknown')
  assert.equal(tabs[activeJobs].length, 5)
})

test('sub-millisecond timestamps break score ties before company and title', () => {
  const jobs = [
    { ...first, title: 'A' },
    { ...first, title: 'B', seen_micros: first.seen_micros + 1 },
    { ...first, title: 'Z', relevance_score: 100 },
    { ...first, title: 'Missing', seen_micros: undefined },
  ]
  const tabs = project({ ...data, jobs })
  assert.deepEqual(
    tabs[activeJobs].slice(1).map((row) => row[2]),
    ['Z', 'B', 'A', 'Missing'],
  )
})

test('a missing or invalid industry fails before the first API request', () => {
  for (const industry of [null, '', 'Applications', 'Unknown']) {
    for (const change of [
      { jobs: [{ ...first, industry }] },
      { roster: [{ name: 'Alpha', industry }] },
    ]) {
      const run = publish({ ...data, ...change })
      assert.throws(() => run.next(), /industry/)
    }
  }
})

test('malformed metadata and protections stop all writes before tab creation', () => {
  const valid = sheet(activeJobs, 1)
  const bad = [
    { sheets: [] },
    { sheets: [valid, sheet(newJobs, 1)] },
    { sheets: [valid, sheet(activeJobs, 2)] },
    { sheets: [sheet(newJobs, -1)] },
    { sheets: [sheet('', 0)] },
    { sheets: [sheet(null, 0)] },
    { sheets: [sheet(' ' + activeJobs, 0)] },
    { sheets: [sheet(newJobs.toUpperCase(), 2)] },
    { sheets: [valid, sheet('Applications', 1)] },
    { sheets: [sheet(companies, '2')] },
    { sheets: [{ ...valid, protectedRanges: null }] },
    { sheets: [{ ...valid, protectedRanges: [{}] }] },
    {
      sheets: [
        {
          properties: {
            sheetId: 0,
            title: status,
            gridProperties: { columnCount: 2, rowCount: 0 },
          },
        },
      ],
    },
  ]
  for (const metadata of bad) {
    const run = publish(data)
    assert.equal(run.next().value.op, 'read sheet protections')
    assert.throws(() => run.next(metadata), /metadata|protected/)
    assert.equal(run.next().done, true)
  }
})

test('lost, reordered and reused creation IDs cannot trigger clearing', () => {
  for (const response of [
    { replies: [] },
    { replies: [{ addSheet: { properties: { title: status, sheetId: 99 } } }] },
    { replies: [{ addSheet: { properties: { title: 'Wrong', sheetId: 101 } } }] },
    { replies: [{ addSheet: { properties: { title: status, sheetId: 0 } } }] },
  ]) {
    const run = publish(data)
    run.next()
    const { sheets } = metadata()
    sheets.pop()
    sheets.push(application)
    const create = run.next({ sheets })
    assert.equal(create.value.op, 'add sheets')
    const { requests } = create.value.input
    assert.equal(requests.length, 1)
    assert.deepEqual(requests[0].addSheet.properties, {
      title: status,
      gridProperties: { rowCount: 100, columnCount: 2 },
    })
    assert.throws(() => run.next(response))
  }
})

test('formatting is acknowledged before the final status update', () => {
  const run = publish(data)
  assert.deepEqual(run.next().value, { op: 'read sheet protections' })
  const { sheets } = metadata()
  sheets.push(application)
  const calls = []
  let step = run.next({ sheets })
  while (!step.done) {
    const { op, input } = step.value
    assert.ok(!JSON.stringify(input).includes('Applications'))
    calls.push(op)
    if (op === 'write ' + status) {
      const rows = input.data[0].values
      assert.equal(rows[3][1], calls.includes('format sheets') ? 'published' : 'publishing')
    }
    if (op === 'format sheets') {
      for (const request of input.requests) {
        assert.ok(!JSON.stringify(request).includes('"sheetId":99'))
      }
    }
    step = run.next({})
  }
  const expected = managed.flatMap((title) => ['clear ' + title, 'write ' + title])
  assert.deepEqual(calls, [...expected, 'format sheets', 'write ' + status])
  assert.deepEqual(step.value, { new_jobs: 1, active_jobs: 1, companies: 2 })
})

test('a transport failure does not advance a partially published view', () => {
  for (const failed of ['clear ' + newJobs, 'write ' + activeJobs, 'format sheets']) {
    const run = publish(data)
    run.next()
    let step = run.next(metadata())
    while (!step.done && step.value.op !== failed) step = run.next({})
    assert.equal(step.value.op, failed)
    assert.throws(() => run.throw(new Error('failed write')), /failed write/)
    assert.equal(run.next().done, true)
  }
})

test('batch sizes use UTF-8 bytes and row offsets survive embedded formulas', () => {
  const rows = [['Title'], ['é'.repeat(750_000)], ['=1+1'], ['+command']]
  const writes = [...writeRows(newJobs, rows)]
  assert.equal(writes.length, 2)
  const chunks = writes.map(({ input }) => {
    assert.equal(input.valueInputOption, 'RAW')
    assert.equal(input.data.length, 1)
    return input.data[0]
  })
  assert.deepEqual(
    chunks.map((chunk) => chunk.range),
    ["'New Jobs'!A1", "'New Jobs'!A3"],
  )
  assert.deepEqual(
    chunks.flatMap((chunk) => chunk.values),
    rows,
  )
})

test('resize and formatting use only exact metadata IDs and confirmed additions', () => {
  const run = publish(data)
  run.next()
  const sheets = managed.slice(1).map((title, index) => sheet(title, 50 + index))
  const small = sheets[0].properties
  small.gridProperties = { rowCount: 1, columnCount: 30 }
  const add = run.next({ sheets: [application, ...sheets.reverse()] }).value
  assert.equal(add.op, 'add sheets')
  assert.deepEqual(
    add.input.requests.map((r) => r.addSheet.properties.title),
    [newJobs],
  )
  const created = sheet(newJobs, 0)
  const resize = run.next({ replies: [{ addSheet: created }] }).value
  assert.equal(resize.op, 'resize sheets')
  assert.deepEqual(resize.input.requests, [
    {
      updateSheetProperties: {
        properties: { sheetId: small.sheetId, gridProperties: { rowCount: 12 } },
        fields: 'gridProperties.rowCount',
      },
    },
  ])
  let step = run.next({})
  while (!step.done && step.value.op !== 'format sheets') step = run.next({})
  assert.equal(step.value.op, 'format sheets')
  const seen = new Set()
  for (const request of step.value.input.requests) {
    assert.equal(Object.keys(request).length, 1)
    const [kind, change] = Object.entries(request)[0]
    switch (kind) {
      case 'updateSheetProperties':
        assert.equal(change.fields, 'gridProperties.frozenRowCount')
        seen.add(change.properties.sheetId)
        break
      case 'setBasicFilter':
        seen.add(change.filter.range.sheetId)
        break
      case 'repeatCell':
        assert.match(
          change.fields,
          /^userEnteredFormat\.(textFormat\.bold|verticalAlignment|wrapStrategy)$/,
        )
        assert.deepEqual(Object.keys(change.cell), ['userEnteredFormat'])
        seen.add(change.range.sheetId)
        break
      case 'updateDimensionProperties':
        assert.equal(change.fields, 'pixelSize')
        seen.add(change.range.sheetId)
        break
      default:
        assert.fail(kind)
    }
  }
  assert.deepEqual(seen, new Set([created, ...sheets].map(({ properties }) => properties.sheetId)))
})
