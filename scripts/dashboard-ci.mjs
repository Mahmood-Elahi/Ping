// Workflow entry points. Ping owns acquisition, synchronization and publication.
// Child output is private until the offline renderer accepts it.
import { spawnSync } from 'node:child_process'
import {
  appendFileSync,
  closeSync,
  lstatSync,
  mkdirSync,
  openSync,
  rmSync,
  rmdirSync,
  writeFileSync,
} from 'node:fs'
import { isAbsolute, join } from 'node:path'

const privateDir = 'ping-private-ci'
const credentials = 'google-service-account.json'
const receipts = 'ping-acquisition.jsonl'
const preflightLog = 'production-preflight.log'
const updateLog = 'dashboard-update.log'
const report = 'dashboard-update.report.jsonl'

function workspace(env) {
  const temp = env.RUNNER_TEMP
  if (!temp || !isAbsolute(temp) || /[\r\n]/.test(temp)) throw new Error('Invalid runner directory')
  return { temp, dir: join(temp, privateDir) }
}

/** Only the service account file path persists across steps. */
export function prepare(env) {
  const keys = [
    'SUPABASE_URL',
    'SUPABASE_SERVICE_ROLE_KEY',
    'GOOGLE_SERVICE_ACCOUNT_JSON',
    'GOOGLE_SHEET_ID',
  ]
  if (!keys.every((key) => env[key]))
    throw new Error('Required production GitHub Secrets are missing.')
  const { temp } = workspace(env)
  const path = join(temp, credentials)
  writeFileSync(path, env.GOOGLE_SERVICE_ACCOUNT_JSON, { flag: 'wx', mode: 0o600 })
  appendFileSync(env.GITHUB_ENV, 'GOOGLE_CREDENTIALS_PATH=' + path + '\n')
}

function childEnvironment(env) {
  const {
    GITHUB_ENV,
    GITHUB_PATH,
    GITHUB_OUTPUT,
    GITHUB_STEP_SUMMARY,
    GOOGLE_SERVICE_ACCOUNT_JSON,
    PING_PUBLIC_REPORT_PATH,
    ...child
  } = env
  return child
}

function checkDirectory(dir) {
  // A previous step may have been interrupted before creating its log.
  try {
    mkdirSync(dir, { mode: 0o700 })
  } catch (error) {
    if (error.code !== 'EEXIST') throw error
  }
  const info = lstatSync(dir)
  if (!info.isDirectory() || info.mode & 0o077) throw new Error('Unsafe private directory')
}

function runPrivate(run, cmd, args, env, path) {
  const log = openSync(path, 'wx', 0o600)
  try {
    const child = run(cmd, args, { env, stdio: ['ignore', log, log] })
    return child.status ?? 1
  } finally {
    closeSync(log)
  }
}

/** Run local configuration checks with the same network filter as tests. */
export function preflight(env, run = spawnSync) {
  const { dir } = workspace(env)
  checkDirectory(dir)
  return runPrivate(
    run,
    'build/offline',
    ['build/ping', 'preflight'],
    childEnvironment(env),
    join(dir, preflightLog),
  )
}

/** Print only validated events, even when the command failed mid-scan.
 * @returns {number} Dashboard exit status, or a failure if reporting failed.
 */
export function update(env, run = spawnSync, write = (text) => process.stdout.write(text)) {
  const { dir } = workspace(env)
  checkDirectory(dir)
  const path = join(dir, report)
  writeFileSync(path, '', { mode: 0o600, flag: 'wx' })
  const args = env.PING_RESUME_SCAN_ID
    ? ['--resume-sync', env.PING_RESUME_SCAN_ID]
    : ['--durable-sync']
  const status = runPrivate(
    run,
    'build/ping',
    ['dashboard', ...args],
    {
      ...childEnvironment(env),
      PING_PUBLIC_REPORT_PATH: path,
    },
    join(dir, updateLog),
  )
  const input = openSync(path, 'r')
  try {
    const result = run('build/offline', ['build/ci-report'], {
      env: { PATH: env.PATH },
      stdio: [input, 'pipe', 'inherit'],
      maxBuffer: 8 * 1024 * 1024,
      encoding: 'utf8',
    })
    if (result.stdout) {
      write(result.stdout)
      writeFileSync(env.GITHUB_STEP_SUMMARY, result.stdout)
    }
    return status || (result.status ?? 1)
  } finally {
    closeSync(input)
  }
}

/** Delete only the files owned by this workflow, including after partial setup. */
export function cleanup(env) {
  const { temp, dir } = workspace(env)
  for (const name of [credentials, receipts]) rmSync(join(temp, name), { force: true })
  const info = lstatSync(dir, { throwIfNoEntry: false })
  if (!info) return
  if (!info.isDirectory()) throw new Error('Unsafe private directory')
  for (const name of [preflightLog, updateLog, report, 'production-preflight.report.jsonl']) {
    rmSync(join(dir, name), { force: true })
  }
  try {
    rmdirSync(dir)
  } catch (error) {
    if (error.code !== 'ENOTEMPTY') throw error
  }
}

async function browser() {
  const { chromium } = await import('playwright')
  const instance = await chromium.launch()
  try {
    const page = await instance.newPage()
    await page.setContent('<title>Ping</title>')
    if ((await page.title()) !== 'Ping') throw new Error('Chromium preflight failed')
  } finally {
    await instance.close()
  }
}

if (import.meta.main) {
  process.umask(0o077)
  const steps = { prepare, preflight, update, cleanup, browser }
  const step = process.argv[2]
  try {
    if (!Object.hasOwn(steps, step)) throw new Error('Invalid step')
    process.exitCode = (await steps[step](process.env)) ?? 0
  } catch {
    // Runner paths and filesystem errors can contain private input.
    console.error('::error::Ping workflow step failed. Check configuration and runner files.')
    process.exitCode = 1
  }
}
