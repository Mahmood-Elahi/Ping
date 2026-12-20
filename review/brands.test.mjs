import assert from 'node:assert/strict'
import test from 'node:test'
import { mappedCoverage } from './brands.mjs'
import { companyRows } from './views.mjs'

const mapping = {
  child_company: 'Child',
  parent_company: 'Parent',
  canonical_source: 'greenhouse:parent',
  match_field: 'departments',
  exact_values: ['Child Group', 'Child Services'],
}
const child = { key: 'parent', mapping }
const parent = {
  key: 'parent',
  scope: 'default',
  status: 'fetched',
  fetched: 7,
  counts: { Child: 2 },
  error: null,
}

test('coverage reflects exact parent annotations without creating child scan evidence', () => {
  const [row] = mappedCoverage([parent], [child])
  assert.deepEqual(row, {
    company: 'Child',
    platform: 'greenhouse:parent',
    status: 'covered_via_parent_source',
    fetched_count: 7,
    matched_count: 2,
    mapped_jobs: 2,
    coverage_relationship: 'parent_company_source',
    canonical_parent: 'Parent',
    parent_source: 'greenhouse:parent',
    parent_scan_status: 'fetched',
    mapping_enabled: true,
    match_field: 'departments',
    match_type: 'exact_normalized',
    accepted_values: mapping.exact_values,
    error: null,
    error_type: null,
    remediation: null,
    warnings: [],
  })
  assert.deepEqual(companyRows([row], {}), [
    [
      'Child',
      'greenhouse:parent',
      'yes',
      'covered_via_parent_source',
      'parent_company_source',
      'Parent',
      2,
    ],
  ])
})

test('default scope wins regardless of completion order; otherwise use the first scope', () => {
  const scoped = { ...parent, scope: 'graduate', counts: { Child: 1 } }
  const other = { ...parent, scope: 'part-time', counts: { Child: 3 } }
  for (const sources of [
    [parent, scoped],
    [scoped, parent, other],
    [scoped, other, parent],
  ]) {
    assert.equal(mappedCoverage(sources, [child])[0].mapped_jobs, 2)
  }
  assert.equal(mappedCoverage([scoped, other], [child])[0].mapped_jobs, 1)
  assert.equal(mappedCoverage([other, scoped], [child])[0].mapped_jobs, 3)
})

test('unconfigured parent cannot inherit another source’s coverage or failure', () => {
  const [row] = mappedCoverage([{ ...parent, key: 'other' }], [child])
  assert.equal(row.status, 'parent_source_not_configured')
  assert.equal(row.parent_scan_status, 'not_scanned')
  assert.equal(row.fetched_count, 0)
  assert.equal(row.mapped_jobs, 0)
  assert.equal(row.error_type, null)
  assert.equal(row.warnings.length, 1)
})

test('technical failure wins over a positive count and stays scoped to the affected parent', () => {
  const failed = { ...parent, status: 'failed_technical', error: 'request_error' }
  const [row] = mappedCoverage([failed], [child])
  assert.equal(row.status, 'parent_failed_technical')
  assert.equal(row.parent_scan_status, 'failed_technical')
  assert.equal(row.error, 'request_error')
  assert.equal(row.error_type, 'inherited_parent_failure')
  assert.equal(row.mapped_jobs, 2)
  assert.ok(!Object.hasOwn(row, 'authoritative_for_absence'))
  assert.ok(!Object.hasOwn(row, 'can_reconcile_absence'))
})

test('mapping order and exact names survive empty and case-distinct counts', () => {
  const children = ['Child', 'CHILD', 'Other', 'constructor'].map((child_company) => ({
    key: 'parent',
    mapping: { ...mapping, child_company },
  }))
  const rows = mappedCoverage([parent], children)
  assert.deepEqual(
    rows.map((row) => row.company),
    children.map((row) => row.mapping.child_company),
  )
  assert.deepEqual(
    rows.map((row) => row.matched_count),
    [2, 0, 0, 0],
  )
  for (const row of rows.slice(1)) {
    assert.equal(row.status, 'mapped_no_current_jobs')
    assert.equal(row.parent_scan_status, 'fetched')
    assert.equal(row.warnings.length, 1)
  }
})
