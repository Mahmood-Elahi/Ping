import { compare, fold, scalar } from './text.mjs'

export const newJobs = 'New Jobs'
export const activeJobs = 'Active Jobs'
export const companies = 'Companies'
export const status = 'System Status'
export const industries = [
  'Tech & AI',
  'Chips & Hardware',
  'Mobility & Robotics',
  'Energy & Industrial',
  'Finance & Fintech',
  'Consumer & Health',
]
export const managed = [newJobs, activeJobs, ...industries, companies, status]

const jobs = [
  ['Score', 70],
  ['Company', 150],
  ['Position', 320, true],
  ['Location', 240, true],
  ['Posting Age', 155],
  ['Urgency', 110],
  ['Why', 300, true],
  ['Apply', 240],
]

/** Header text, column width in pixels, and whether to wrap. */
export function columns(tab) {
  switch (tab) {
    case newJobs:
      return [...jobs, ['Recent Activity', 220], ['Employer Posted', 145], ['Ping Discovered', 145]]
    case companies:
      return [
        ['Company', 170],
        ['Platform', 130],
        ['Enabled', 90],
        ['Latest Scan Status', 240, true],
        ['Coverage Relationship', 190, true],
        ['Canonical Parent', 170],
        ['Mapped Jobs', 100],
      ]
    case status:
      return [
        ['Metric', 220, true],
        ['Value', 320, true],
      ]
    default:
      return jobs
  }
}

/** Preserve numbers and booleans in Sheets. Flatten structured evidence in key order. */
export function cell(value) {
  if (value == null) return ''
  if (JSON.isRawJSON(value)) return value.rawJSON
  if (Array.isArray(value))
    return value
      .filter((item) => item != null)
      .map((item) => (JSON.isRawJSON(item) ? item.rawJSON : String(item).trim()))
      .join('; ')
  if (typeof value === 'object')
    return Object.keys(value)
      .sort(compare)
      .map((key) => key + '=' + cell(value[key]))
      .join('; ')
  return value
}

const valueOr = (row, key, fallback) => (Object.hasOwn(row, key) ? row[key] : fallback)

// Legacy date normalization and microsecond sort keys are supplied by Go.
function timestamp(value) {
  if (!value) return ''
  return new Date(value).toISOString().slice(0, 19) + 'Z'
}

export function jobRow(row) {
  const band = scalar(row.freshness_band)
  const age =
    band && scalar(row.source_posted_at)
      ? band.replaceAll('_', ' ').replace(/\b\w/g, (c) => c.toUpperCase())
      : 'Posting Date Unknown'
  return [
    valueOr(row, 'relevance_score', row.score),
    row.company,
    valueOr(row, 'title', row.position),
    row.location,
    age,
    row.urgency_band,
    row.positive_signals,
    valueOr(row, 'apply_url', row.url),
  ].map(cell)
}

function activity(job, posted, recent) {
  const labels = []
  if (posted) labels.push('Newly Posted')
  if (recent) labels.push('Recently Discovered')
  let date = scalar(job.source_posted_at).slice(0, 10)
  if (date && job.posting_date_basis === 'relative') date = 'Approx. ' + date
  const seen = ['', 'observed_at_scan'].includes(scalar(job.first_seen_basis))
    ? timestamp(job.first_seen_at).slice(0, 10)
    : ''
  return [labels.join(' / '), date, seen]
}

function compareJobs(a, b) {
  const score = (row) => Number(valueOr(row, 'relevance_score', valueOr(row, 'score', 0)))
  const title = (row) => fold(scalar(row.title) || scalar(row.position))
  return (
    score(b) - score(a) ||
    (b.seen_micros ?? -Infinity) - (a.seen_micros ?? -Infinity) ||
    compare(fold(a.company), fold(b.company)) ||
    compare(title(a), title(b))
  )
}

export function companyRows(roster, statuses) {
  const rows = roster.map((company) => {
    const name = scalar(company.name) || scalar(company.company)
    const enabled = valueOr(company, 'enabled', true) === true ? 'yes' : 'no'
    return [
      name,
      cell(company.platform),
      enabled,
      valueOr(statuses, name, cell(company.status)),
      scalar(company.coverage_relationship) || 'canonical_source',
      cell(company.canonical_parent),
      cell(company.mapped_jobs),
    ]
  })
  return rows.sort((a, b) => compare(fold(a[0]), fold(b[0])))
}

export function statusRows(run, statuses, coverage, published = false) {
  const state = run.success === true ? 'success' : run.success === false ? 'failed' : 'unknown'
  const d = run.diagnostics ?? {}
  const summary = d.source_summary ?? {}
  const rows = [
    ['Most Recent Scan Status', state],
    ['Scan Success', published ? true : valueOr(d, 'scan_success', run.success)],
    ['Publication Status', published ? 'published' : valueOr(d, 'publication_status', 'unknown')],
    ['Start Time', timestamp(run.started_at)],
    ['Completion Time', timestamp(run.completed_at)],
    ['Runtime Seconds', d.runtime_seconds],
    ['Companies Checked', run.companies_checked],
    ['Canonical Sources Checked', run.companies_checked],
    ['Complete Sources', summary.complete],
    ['Incomplete Sources', summary.incomplete],
    ['Failed Sources', summary.failed],
    ['Mapped Child Brands Covered', coverage.mapped_child_brands_covered],
    ['Total Original Companies Covered', coverage.total_original_companies_covered],
    ['Jobs Fetched', run.jobs_fetched],
    ['Normalized Jobs', d.normalized_jobs],
    ['Jobs Retained', run.jobs_retained],
    ['Final Ranked Jobs', d.ranked_jobs],
    ['Inserted Count', run.jobs_inserted],
    ['Updated Count', run.jobs_updated],
    ['Unchanged Count', run.jobs_unchanged],
    ['Missing Counts Advanced', d.missing_incremented],
    ['Jobs Closed', d.closed],
    ['Exclusion Counts', run.exclusion_counts],
    ['Coverage Report Path', run.coverage_report_path],
    ['Ranked Artifact Path', run.ranked_artifact_path],
  ]
  for (const name of Object.keys(statuses).sort(compare))
    rows.push(['Collector Status: ' + name, statuses[name]])
  return rows.map(([label, value]) => [label, cell(value)])
}

/**
 * Build every view before any write. Use the reviewed company mapping supplied
 * by Go even if another industry looks plausible from an employer's name.
 */
export function project({ jobs, roster, statuses, coverage, latest }) {
  const tabs = Object.fromEntries(
    managed.map((title) => [title, [columns(title).map(([name]) => name)]]),
  )
  for (const row of roster) {
    if (!industries.includes(row.industry)) throw new Error('missing industry')
  }
  tabs[companies].push(...companyRows(roster, statuses))
  tabs[status].push(...statusRows(latest, statuses, coverage))
  for (const job of jobs.toSorted(compareJobs)) {
    if (job.status && job.status !== 'active') continue
    const posted = job.freshness_band === 'new' && !!scalar(job.source_posted_at)
    const recent = job.recently_discovered
    const row = jobRow(job)
    if (posted || recent) tabs[newJobs].push([...row, ...activity(job, posted, recent)])
    if (job.discovery_only === true) continue
    if (!industries.includes(job.industry)) throw new Error('missing industry')
    tabs[activeJobs].push(row)
    tabs[job.industry].push(row)
  }
  return tabs
}
