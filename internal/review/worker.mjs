import { exactInteger } from './text.mjs'
import { select } from './selection.mjs'
import { mappedCoverage } from './brands.mjs'
import { normalizeProfile } from './profile.mjs'
import { openJobs } from './local.mjs'
import { coverageReport, csvRows } from './reports.mjs'
import { publish } from './sheets.mjs'
import { frames } from '../browser/protocol.mjs'
import { clauses, education } from './education.mjs'
import { priority } from './eligibility.mjs'
import { defenseWork, preferences } from './preferences.mjs'
import { filterRows, diagnostics } from './diagnostics.mjs'
import { scoreRow, rankOrder } from './ranking.mjs'

/** Score independently of the output gate, including unfiltered review inputs. */
function score(row, args) {
  const { job, sections } = row
  if (!args.student) return scoreRow(row, args)
  if (defenseWork(job, args.profile)) return { excluded: true }
  const annotation = education(clauses(sections))
  job.raw_metadata = { ...job.raw_metadata, ...annotation }
  if (!annotation.exclusion_reason && job.raw_metadata.exclusion_reason === 'graduate_only')
    delete job.raw_metadata.exclusion_reason
  return { ...scoreRow(row, args), annotation }
}

// Each publication owns a fresh worker. Send jobs in bounded batches and
// resume the generator only after the previous HTTP operation succeeded.
const jobs = []
let publication
let database
// Keep each stateful exchange on its own process. A failed publication
// cannot be resumed or restarted without a new metadata check.
let session
function checkRequest(op, args) {
  if (!args || typeof args !== 'object' || Array.isArray(args)) throw new Error('invalid input')
  const mode = op.startsWith('local_')
    ? 'local'
    : ['publish', 'sheet_jobs', 'sheet_reply'].includes(op)
      ? 'sheets'
      : 'review'
  if (session && session !== mode) throw new Error('unexpected worker mode')
  if (mode === 'local' && !database && op !== 'local_open') throw new Error('closed database')
  if (mode === 'sheets' && op === 'sheet_reply' && !publication) throw new Error('no publication')
  if (['priority', 'score', 'filter', 'ranked_csv', 'sheet_jobs'].includes(op)) {
    if (!Array.isArray(args.rows) || args.rows.length > 256) throw new Error('invalid batch')
  }
  session = mode
}

async function evaluate(op, args) {
  checkRequest(op, args)
  switch (op) {
    case 'local_open':
      if (database) throw new Error('database already open')
      database = await openJobs(args.path)
      return {}
    case 'local_exists':
      return { exists: database.exists(args.url) }
    case 'local_save':
      try {
        return { added: await database.save(args.row, args.now) }
      } catch {
        return { failed: true }
      }
    case 'local_stats':
      return database.stats()
    case 'preferences':
      return preferences(args.job, args.profile, args.location)
    case 'profile':
      try {
        return normalizeProfile(args.candidate)
      } catch (error) {
        return { invalid: error.message }
      }
    case 'coverage':
      return coverageReport(args)
    case 'ranked_csv':
      return { rows: args.rows.map((row) => csvRows(args.headers, [row], false)) }
    case 'sheet_jobs':
      if (publication) throw new Error('publication in progress')
      jobs.push(...args.rows)
      return { rows: args.rows.map(() => true) }
    case 'publish':
      if (publication) throw new Error('publication in progress')
      publication = publish({ ...args, jobs })
      return publication.next()
    case 'sheet_reply':
      const next = publication.next(args)
      if (next.done) session = 'finished'
      return next
    case 'select':
      return { indices: select(args.rows, args.limit) }
    case 'brands':
      return { rows: mappedCoverage(args.sources, args.mappings) }
    case 'priority':
      return { rows: args.rows.map(priority) }
    case 'filter':
      if (args.student) for (const row of args.rows) row.units = clauses(row.sections)
      return filterRows(args)
    case 'diagnostics':
      return diagnostics(args.parts)
    case 'score':
      return { rows: args.rows.map((row) => score(row, args)) }
    case 'order':
      return { indices: rankOrder(args.rows, args) }
    default:
      throw new Error('unknown operation')
  }
}

try {
  for await (const { id, op, args } of frames(process.stdin, 16 * 1024 * 1024, exactInteger)) {
    const reply = { v: 1, id, type: 'result', requests: 0, actions: 0, status: 0 }
    try {
      const data = await evaluate(op, args)
      process.stdout.write(JSON.stringify({ ...reply, ok: true, data }) + '\n')
    } catch (error) {
      if (session === 'sheets') session = 'finished'
      process.stdout.write(
        JSON.stringify({
          ...reply,
          ok: false,
          error: {
            code:
              error.message === 'managed worksheet is protected' ? 'protected' : 'invalid_request',
            phase: 'input',
          },
        }) + '\n',
      )
    }
  }
} catch {
  process.exitCode = 2
} finally {
  database?.close()
}
