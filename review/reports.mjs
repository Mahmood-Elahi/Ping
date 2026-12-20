import { cell } from './views.mjs'
import { compare, clean, scalar } from './text.mjs'

const identity = ['company', 'title', 'location']
const ordinary = [
  'relevance_score',
  'relevance_band',
  'relevance_reasons',
  'relevance_penalties',
  'url',
  'source',
  'updated_at',
]
const freshness = [
  'freshness_band',
  'age_days',
  'freshness_age_source',
  'source_posted_at',
  'first_seen_at',
  'first_seen_age_hours',
  'last_seen_at',
  'first_seen_basis',
  'source_closes_at',
  'deadline_days_remaining',
  'urgency_band',
  'urgency_score',
  'urgency_reasons',
  'lifecycle_status',
  'missing_scan_count',
  'status',
  'is_active',
  'removed_at',
  'freshness_reasons',
  'date_parse_errors',
]
const preference = [
  'role_relevance_score',
  'candidate_preference_score',
  'ranking_score',
  'term_match',
  'duration_months',
  'duration_match',
  'geography_match',
  'work_arrangement',
  'matched_domain_clusters',
  'domain_match_score',
  'multi_domain_bonus',
  'candidate_preference_reasons',
  'international_work_authorization_required',
]
const studentFields = [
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

export function rankedColumns({ student, preferences, timing }) {
  if (!student) return [...identity, ...ordinary]
  return [
    ...identity,
    ...(timing ? freshness : []),
    ...(preferences ? preference : []),
    ...studentFields,
  ]
}

export const coverageColumns = [
  'company',
  'status',
  'matched_count',
  'fetched_count',
  'scan_state',
  'source_health_code',
  'source_activation_state',
  'inventory_authority',
  'positive_inventory_usable',
  'result_authority',
  'authoritative_for_absence',
  'can_reconcile_absence',
  'scan_completeness_reason',
  'stop_reason',
  'terminal_evidence_type',
  'total_available',
  'platform',
  'source',
  'error',
  'error_type',
  'remediation',
  'coverage_relationship',
  'canonical_parent',
  'parent_scan_status',
  'mapped_jobs',
  'mapping_enabled',
  'match_field',
  'warnings',
]

const failureStates = [
  'manual_review_required',
  'failed_technical',
  'not_implemented',
  'partial_linkedin_only',
]
const order = [
  'fetched',
  'fetched_no_matching_roles',
  ...failureStates,
  'covered_via_parent_source',
  'mapped_no_current_jobs',
  'parent_failed_technical',
  'parent_source_not_configured',
]

function sourceLabel(row) {
  const label = scalar(row.parent_source) || scalar(row.slug)
  if (label) return label
  const tenant = scalar(row.tenant)
  if (tenant) {
    const site = scalar(row.site_id)
    return site ? tenant + ':' + site : tenant
  }
  return (row.site_ids ?? []).join(', ')
}

function csvCoverage(row) {
  return {
    ...row,
    source: sourceLabel(row),
    inventory_authority: scalar(row.inventory_authority) || 'authoritative',
    result_authority: scalar(row.result_authority) || 'incomplete',
    coverage_relationship: scalar(row.coverage_relationship) || 'canonical_source',
    parent_scan_status: scalar(row.parent_scan_status) || scalar(row.status),
    scan_state: scalar(row.scan_state) || scalar(row.scan_health),
    positive_inventory_usable: row.positive_inventory_usable ?? false,
    authoritative_for_absence: row.authoritative_for_absence ?? false,
    can_reconcile_absence: row.can_reconcile_absence ?? false,
  }
}

function display(value) {
  if (typeof value === 'boolean') return value ? 'True' : 'False'
  return String(cell(value))
}

/** Match encoding/csv with UseCRLF, including quoted leading whitespace. */
function csvField(value) {
  const text = display(value)
  if (text !== '\\.' && !/^[\s]|[",\r\n]/u.test(text)) return text
  return '"' + text.replaceAll('"', '""').replaceAll('\r', '').replaceAll('\n', '\r\n') + '"'
}

export function csvRows(headers, rows, header) {
  const lines = header ? [headers.join(',')] : []
  for (const row of rows) lines.push(headers.map((key) => csvField(row[key])).join(','))
  return lines.length ? lines.join('\r\n') + '\r\n' : ''
}

function note(row) {
  if (scalar(row.error)) return scalar(row.error)
  if (row.status === 'fetched_no_matching_roles')
    return 'Fetched successfully. No roles matched current filters.'
  if (row.status === 'fetched') return 'Fetched successfully.'
  if (row.coverage_relationship === 'parent_company_source')
    return `Covered via ${row.canonical_parent} with ${row.mapped_jobs} exact mapped jobs.`
  return ''
}

function tableRow(...cells) {
  return (
    '| ' + cells.map((value) => clean(display(value)).replaceAll('|', '\\|')).join(' | ') + ' |'
  )
}

/** @param {object} report Summary counts and paths from the finalized scan. */
function markdown(report, rows, failures) {
  const { health, original, paths, byCompany, matched, sources, brands } = report
  const lines = [
    '# Company Careers Coverage',
    '',
    '## Summary',
    '',
    '- Canonical sources checked: ' + sources,
    '- Mapped child brands represented: ' + brands,
    '- Matched jobs: ' + matched,
    '- Coverage health: ' + health.coverage_health,
    '- Complete sources: ' + health.complete,
    '- Incomplete sources: ' + health.incomplete,
    '- Failed sources: ' + health.failed,
  ]
  if (original && Object.keys(original).length) {
    lines.push(
      `- Original-list companies covered: ${original.total_original_companies_covered}/${original.original_list_total}`,
      '- Mapped child brands covered: ' + original.mapped_child_brands_covered,
    )
  }
  const counts = Object.groupBy(rows, (row) => row.status)
  for (const name of [...order, 'cooldown_skipped']) {
    if (counts[name]) lines.push(`- ${name}: ${counts[name].length}`)
  }
  lines.push('', '## Artifacts', '')
  if (paths.jobs && matched) lines.push('- Jobs output: `' + paths.jobs + '`')
  lines.push(
    '- Ranked review output: `' + paths.ranked + '`',
    '- Coverage JSON: `' + paths.coverage + '`',
    '- Failure JSON: `' + paths.failures + '`',
  )
  if (failures.length) {
    lines.push(
      '',
      '## Failures And Manual Follow-Up',
      '',
      '| Company | Status | Error Type | Error | Remediation |',
      '|---|---|---|---|---|',
    )
    for (const row of failures)
      lines.push(tableRow(row.company, row.status, row.error_type, row.error, row.remediation))
  }
  lines.push(
    '',
    '## Company Coverage',
    '',
    '| Company | Status | Matched | Fetched | Platform | Source | Notes |',
    '|---|---:|---:|---:|---|---|---|',
  )
  for (const row of rows) {
    lines.push(
      tableRow(
        row.company,
        row.status,
        row.matched_count,
        row.fetched_count,
        row.platform,
        sourceLabel(row),
        note(row),
      ),
    )
  }
  if (matched) {
    lines.push('', '## Matched Jobs By Company', '', '| Company | Count |', '|---|---:|')
    const names = Object.keys(byCompany).sort(
      (a, b) => byCompany[b] - byCompany[a] || compare(a, b),
    )
    for (const name of names) lines.push(tableRow(name, byCompany[name]))
  }
  return lines.join('\n') + '\n'
}

/** Never infer authority from a match, status label, or parent mapping. */
export function coverageReport(report) {
  const position = (row) => {
    const i = order.indexOf(row.status)
    return i < 0 ? order.length : i
  }
  const rows = report.coverage.toSorted(
    (a, b) => position(a) - position(b) || compare(scalar(a.company), scalar(b.company)),
  )
  const failures = rows.filter((row) => failureStates.includes(row.status))
  return {
    failures,
    markdown: markdown(report, rows, failures),
    csv: csvRows(coverageColumns, rows.map(csvCoverage), true),
    rankedColumns: rankedColumns(report),
  }
}
