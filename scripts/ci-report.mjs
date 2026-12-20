const stages = new Set([
  'configuration',
  'google_sheets_initialization',
  'supabase_initialization',
  'journal_check',
  'journal_freeze',
  'lifecycle_state_retrieval',
  'company_scanning',
  'job_ranking',
  'supabase_synchronization',
  'source_health_persistence',
  'dashboard_data_retrieval',
  'google_sheets_publication',
  'publication_status_persistence',
])
const resultStates = new Set(['complete', 'incomplete', 'failed'])
const stageStates = new Set(['started', 'succeeded', 'failed', 'skipped'])
const failureStages = new Set([
  'identity',
  'listing',
  'detail',
  'navigation',
  'pagination',
  'normalization',
  'reconciliation',
  'admission',
  'unknown',
])
const failureDetails = new Set([
  'missing_location',
  'missing_apply',
  'missing_identity',
  'collection_mutation',
  'repeated_window',
  'inventory_mismatch',
  'invalid_response',
  'missing_terminal',
  'safety_limit',
  'http_failure',
  'transport_failure',
  'admission',
  'other',
])
const counts = [
  'jobs_fetched',
  'jobs_retained',
  'final_ranked_jobs',
  'authoritative_sources',
  'configured_sources',
]

function invalid() {
  throw new Error('invalid report')
}

function checkFields(row, strings, flags = []) {
  for (const key of strings) {
    if (row[key] != null && typeof row[key] !== 'string') invalid()
  }
  for (const key of flags) {
    if (row[key] != null && typeof row[key] !== 'boolean') invalid()
  }
}

/** Render only allowlisted fields. Never forward a private error, URL or row.
 * @param {Record<string,unknown>} event
 * @param {Record<string,string>} roster Exact employer name to adapter family.
 * @returns {string|undefined} Safe text for the CI log and summary.
 */
export function project(event, roster) {
  if (event?.v !== 1) invalid()
  checkFields(
    event,
    ['type', 'name', 'stage', 'status', 'coverage'],
    ['restarted', 'absence_authority'],
  )
  const failure = event.evidence ?? {}
  if (typeof failure !== 'object' || Array.isArray(failure)) invalid()
  checkFields(failure, ['adapter', 'stage', 'detail'])
  for (const key of counts) {
    const n = event[key] ?? 0
    if (!Number.isSafeInteger(n) || n < 0 || n > 20_000_000) invalid()
  }
  const { name, status } = event
  const prefix = 'Ping report: '
  switch (event.type) {
    case 'stage':
      if (stages.has(event.stage) && stageStates.has(status))
        return prefix + `Stage ${event.stage} ${status}`
      return
    case 'ranking_summary':
      return prefix + 'Ranked jobs ' + (event.final_ranked_jobs ?? 0)
    case 'authoritative_coverage': {
      const actual = event.authoritative_sources ?? 0
      const total = event.configured_sources ?? 0
      if (actual <= total) return prefix + `Authoritative sources ${actual}/${total}`
      return
    }
  }
  if (!name || !Object.hasOwn(roster, name) || /::|##\[|[\p{C}\p{Zl}\p{Zp}]/u.test(name)) return
  const quoted = JSON.stringify(name)
  const family = roster[name]
  switch (event.type) {
    case 'company': {
      const fetched = event.jobs_fetched ?? 0
      const retained = event.jobs_retained ?? 0
      if (resultStates.has(status) && retained <= fetched) {
        return prefix + `Company ${quoted} ${status} fetched=${fetched} retained=${retained}`
      }
      return
    }
    case 'eightfold_terminal': {
      const authority = event.absence_authority ?? false
      if (
        family === 'eightfold' &&
        resultStates.has(event.coverage) &&
        (!authority || event.coverage === 'complete')
      ) {
        return (
          prefix +
          `Eightfold terminal ${quoted} ${event.coverage} restarted=${event.restarted ?? false} absence=${authority}`
        )
      }
      return
    }
    case 'source_failure':
      if (
        family === failure.adapter &&
        failureStages.has(failure.stage) &&
        failureDetails.has(failure.detail)
      ) {
        return prefix + `Source failure ${quoted} ${family} ${failure.stage} ${failure.detail}`
      }
  }
}

/** The Go launcher prepends a validated roster and bounds total input.
 * Emit valid preceding rows even if a later record is torn.
 */
export async function render(input, write) {
  let pending = Buffer.alloc(0)
  let roster
  let count = 0
  const decode = new TextDecoder('utf-8', { fatal: true })
  function line(bytes) {
    if (!roster) {
      roster = JSON.parse(decode.decode(bytes))
      if (!roster || typeof roster !== 'object' || Array.isArray(roster)) invalid()
      return
    }
    if (++count > 2048 || bytes.length >= 4096) invalid()
    const output = project(JSON.parse(decode.decode(bytes)), roster)
    if (output) write(output + '\n')
  }
  for await (const chunk of input) {
    let data = pending.length ? Buffer.concat([pending, chunk]) : chunk
    let end
    while ((end = data.indexOf(10)) >= 0) {
      line(data.subarray(0, end))
      data = data.subarray(end + 1)
    }
    if (data.length >= (roster ? 4096 : 1024 * 1024)) invalid()
    pending = data
  }
  if (pending.length) line(pending)
  if (!count) invalid()
}

if (import.meta.main) {
  try {
    await render(process.stdin, (text) => process.stdout.write(text))
  } catch {
    process.exitCode = 1
  }
}
