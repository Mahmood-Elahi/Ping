import { readFileSync } from 'node:fs'
import test from 'node:test'
import assert from 'node:assert/strict'
import { studentLocation } from './eligibility.mjs'
import { relevance } from './ranking.mjs'
import { jobRow, companyRows, statusRows, columns, managed } from './views.mjs'
import { formatting } from './sheets.mjs'

/** Replay the original files in place. The Go suite checks the profile
 * loader and the cases that depend on provider HTML or lifecycle dates.
 */
function examples(file) {
  const path = new URL(`../internal/ping/testdata/${file}.jsonl`, import.meta.url)
  return readFileSync(path, 'utf8').trim().split('\n').map(JSON.parse)
}

const contracts = {
  location: studentLocation,
  ordinary: ({ job }) => relevance(job, 'software engineer, systems; staff', ['Calgary', 'Canada']),
  dashboard_job_row: ({ input }) => jobRow(...input),
  company_rows: ({ input }) => companyRows(...input),
  system_status_rows: ({ input }) => statusRows(...input),
  formatting: ({ inputs }) => {
    const tabs = {}
    const ids = {}
    assert.deepEqual(
      inputs.map((item) => item.name),
      managed,
    )
    for (const { name, headers, n, id } of inputs) {
      assert.deepEqual(
        columns(name).map(([header]) => header),
        headers,
      )
      tabs[name] = Array(n)
      ids[name] = id
    }
    return formatting(tabs, ids)
  },
}
for (const [name, run] of Object.entries(contracts)) {
  const cases = examples(name)
  test(`${name} matches ${cases.length} golden cases`, () => {
    assert.ok(cases.length)
    for (const [index, fixture] of cases.entries()) {
      assert.deepEqual(run(fixture), fixture.want, `${name} row ${index + 1} ${fixture.origin}`)
    }
  })
}
