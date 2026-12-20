import test from 'node:test'
import assert from 'node:assert/strict'
import { coverageColumns, coverageReport, csvRows, rankedColumns } from './reports.mjs'

const jobFields = ['company', 'title', 'location']
const plain = [
  ...jobFields,
  'relevance_score',
  'relevance_band',
  'relevance_reasons',
  'relevance_penalties',
  'url',
  'source',
  'updated_at',
]
const studentTail = [
  'relevance_score',
  'relevance_band',
  'matched_categories',
  'title_signals',
  'matching_rule',
  'seasons',
  'positive_signals',
  'negative_signals',
  'location_status',
  'education_eligibility',
  'education_reason',
  'education_evidence',
  'url',
  'source',
  'updated_at',
]

test('review columns follow enabled features in the historical export order', () => {
  assert.deepEqual(rankedColumns({}), plain)
  assert.deepEqual(rankedColumns({ student: false, preferences: true, timing: true }), plain)
  assert.deepEqual(rankedColumns({ student: true }), [...jobFields, ...studentTail])
  const complete = rankedColumns({ student: true, preferences: true, timing: true })
  assert.equal(complete.length, 51)
  assert.equal(complete[3], 'freshness_band')
  assert.equal(complete[23], 'role_relevance_score')
  assert.equal(complete[36], 'relevance_score')
  assert.equal(new Set(complete).size, complete.length)
  assert.deepEqual(rankedColumns({ student: true, timing: true }), [
    ...complete.slice(0, 23),
    ...studentTail,
  ])
  assert.deepEqual(rankedColumns({ student: true, preferences: true }), [
    ...jobFields,
    ...complete.slice(23),
  ])
})

test('CSV handles commas, embedded quotes, literal backslashes, and CRLF records', () => {
  const headers = ['company', 'title', 'location']
  const rows = [
    { company: ' Example', title: 'Machine learning, AI', location: 'Québec' },
    { company: '\\.', title: 'A "quoted" title', location: 'Canada\r\nRemote' },
    { company: 'A', title: 'line\nbreak', location: null },
  ]
  assert.equal(
    csvRows(headers, rows, true),
    [
      'company,title,location',
      '" Example","Machine learning, AI",Québec',
      '"\\.","A ""quoted"" title","Canada\r\nRemote"',
      'A,"line\r\nbreak",',
      '',
    ].join('\r\n'),
  )
  assert.equal(csvRows(headers, [], true), 'company,title,location\r\n')
  assert.equal(csvRows(headers, [], false), '')
})

test('CSV flattens metadata, preserves explicit false and zero, and leaves unknowns blank', () => {
  const row = {
    categories: ['firmware', ' software ', null],
    evidence: { z: false, a: { value: 'yes' } },
    yes: true,
    no: false,
    count: 0,
  }
  assert.equal(
    csvRows(['categories', 'evidence', 'yes', 'no', 'count', 'unobserved'], [row], false),
    'firmware; software,a=value=yes; z=false,True,False,0,\r\n',
  )
})

function report(coverage) {
  return {
    coverage,
    sources: coverage.length,
    brands: 0,
    matched: 0,
    byCompany: {},
    paths: {
      jobs: 'jobs.json',
      ranked: 'ranked.json',
      coverage: 'coverage.json',
      failures: 'failures.json',
    },
    health: { coverage_health: 'degraded', complete: 1, incomplete: 1, failed: 1 },
  }
}

test('partial positives, manual failures and mapped children keep distinct coverage semantics', () => {
  const rows = [
    {
      company: 'Manual|Check',
      status: 'manual_review_required',
      error: 'Needs\nreview',
      remediation: 'Check | manually',
    },
    {
      company: 'Beta',
      status: 'cooldown_skipped',
      inventory_authority: 'discovery_only',
      result_authority: 'incomplete',
    },
    {
      company: 'Brand',
      status: 'mapped_no_current_jobs',
      coverage_relationship: 'parent_company_source',
      canonical_parent: 'Example',
      mapped_jobs: 0,
      parent_scan_status: 'fetched',
      parent_source: 'example',
    },
    {
      company: 'Example',
      slug: 'example',
      status: 'fetched',
      scan_state: 'incomplete',
      matched_count: 1,
      fetched_count: 3,
      authoritative_for_absence: false,
      can_reconcile_absence: false,
    },
    { company: 'Linked', status: 'partial_linkedin_only' },
    { company: 'ParentFailure', status: 'parent_failed_technical', error: 'parent unavailable' },
  ]
  const result = coverageReport({
    ...report(rows),
    byCompany: { Example: 1 },
    matched: 1,
    brands: 1,
    original: {
      original_list_total: 8,
      total_original_companies_covered: 6,
      mapped_child_brands_covered: 1,
    },
  })
  assert.deepEqual(result.failures, [rows[0], rows[4]])
  assert.match(result.markdown, /Manual\\\|Check/)
  assert.match(result.markdown, /Needs review/)
  assert.match(result.markdown, /Covered via Example with 0 exact mapped jobs/)
  assert.match(result.markdown, /Original-list companies covered: 6\/8/)
  assert.match(result.markdown, /Jobs output: `jobs.json`/)
  assert.match(result.markdown, /cooldown_skipped: 1/)
  assert.equal(rows[0].company, 'Manual|Check')
  const first = result.csv.split('\r\n')[1].split(',')
  assert.equal(first[coverageColumns.indexOf('company')], 'Example')
  assert.equal(first[coverageColumns.indexOf('scan_state')], 'incomplete')
  assert.equal(first[coverageColumns.indexOf('can_reconcile_absence')], 'False')
})

test('source label precedence and company count ties are deterministic', () => {
  const coverage = [
    { company: 'Zero', status: 'fetched_no_matching_roles', tenant: 'org', site_id: 'board' },
    { company: 'Beta', status: 'fetched', site_ids: ['Canada', 'United States'] },
    { company: 'Alpha', status: 'fetched', slug: 'slug', tenant: 'unused' },
  ]
  const { markdown, csv } = coverageReport({
    ...report(coverage),
    matched: 5,
    byCompany: { Beta: 2, Zero: 1, Alpha: 2 },
  })
  assert.match(markdown, /org:board/)
  assert.match(markdown, /Fetched successfully. No roles matched current filters./)
  assert.doesNotMatch(markdown, /unused/)
  assert.match(csv, /"Canada, United States"/)
  assert.ok(markdown.endsWith('| Alpha | 2 |\n| Beta | 2 |\n| Zero | 1 |\n'))
})

test('empty reports have a header and health summary without implying an inventory', () => {
  const { failures, markdown, csv } = coverageReport(report([]))
  assert.deepEqual(failures, [])
  assert.equal(csv, coverageColumns.join(',') + '\r\n')
  assert.doesNotMatch(markdown, /Jobs output|Failures And Manual|Matched Jobs By Company/)
  assert.match(markdown, /Coverage health: degraded/)
  assert.match(markdown, /Matched jobs: 0/)
})
