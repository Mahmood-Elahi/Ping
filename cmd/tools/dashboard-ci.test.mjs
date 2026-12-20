import assert from 'node:assert/strict'
import test from 'node:test'
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  statSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { cleanup, preflight, prepare, update } from './dashboard-ci.mjs'

// Every subprocess is a stub. Never inherit actual runner credentials.
function runner(t) {
  const temp = mkdtempSync(join(tmpdir(), 'ping workflow '))
  t.after(() => rmSync(temp, { recursive: true, force: true }))
  return {
    RUNNER_TEMP: temp,
    PATH: '/example/bin',
    GITHUB_ENV: join(temp, 'environment'),
    GITHUB_STEP_SUMMARY: join(temp, 'summary'),
    GITHUB_PATH: 'private',
    GITHUB_OUTPUT: 'private',
    GITHUB_SHA: 'a'.repeat(40),
    GITHUB_RUN_ID: '123',
    SUPABASE_URL: 'https://database.invalid',
    SUPABASE_SERVICE_ROLE_KEY: 'test value',
    GOOGLE_SERVICE_ACCOUNT_JSON: '{\n "example": true\n}',
    GOOGLE_SHEET_ID: 'test sheet',
    GOOGLE_CREDENTIALS_PATH: join(temp, 'google-service-account.json'),
    PING_ACQUISITION_RECEIPTS: join(temp, 'ping-acquisition.jsonl'),
    PING_WORKDAY_ADAPTIVE_SCHEDULER: 'false',
  }
}
const permissions = (path) => statSync(path).mode & 0o777
const read = (path) => readFileSync(path, 'utf8')
const directory = (env) => join(env.RUNNER_TEMP, 'ping-private-ci')

test('preparation writes only the filename to the runner environment', (t) => {
  const env = runner(t)
  prepare(env)
  assert.equal(read(env.GOOGLE_CREDENTIALS_PATH), env.GOOGLE_SERVICE_ACCOUNT_JSON)
  assert.equal(permissions(env.GOOGLE_CREDENTIALS_PATH), 0o600)
  assert.equal(
    read(env.GITHUB_ENV),
    'GOOGLE_CREDENTIALS_PATH=' + env.GOOGLE_CREDENTIALS_PATH + '\n',
  )
  assert.throws(() => prepare(env), { code: 'EEXIST' })
})

test('incomplete configuration never creates a partial service account file', (t) => {
  const env = runner(t)
  for (const key of [
    'GOOGLE_SERVICE_ACCOUNT_JSON',
    'GOOGLE_SHEET_ID',
    'SUPABASE_URL',
    'SUPABASE_SERVICE_ROLE_KEY',
  ]) {
    assert.throws(() => prepare({ ...env, [key]: '' }), /missing/)
  }
  for (const path of ['', 'relative', env.RUNNER_TEMP + '\nINJECTED=1']) {
    assert.throws(() => prepare({ ...env, RUNNER_TEMP: path }), /directory/)
  }
  assert.deepEqual(readdirSync(env.RUNNER_TEMP), [])
})

function checkPrivateChild(env, options) {
  assert.equal(options.stdio[0], 'ignore')
  assert.equal(options.stdio[1], options.stdio[2])
  assert.equal(typeof options.stdio[1], 'number')
  for (const key of [
    'GITHUB_ENV',
    'GITHUB_PATH',
    'GITHUB_OUTPUT',
    'GITHUB_STEP_SUMMARY',
    'GOOGLE_SERVICE_ACCOUNT_JSON',
  ]) {
    assert.equal(Object.hasOwn(options.env, key), false)
  }
  for (const key of [
    'GOOGLE_CREDENTIALS_PATH',
    'SUPABASE_URL',
    'SUPABASE_SERVICE_ROLE_KEY',
    'GOOGLE_SHEET_ID',
    'GITHUB_SHA',
    'GITHUB_RUN_ID',
    'PING_ACQUISITION_RECEIPTS',
    'PING_WORKDAY_ADAPTIVE_SCHEDULER',
  ]) {
    assert.equal(options.env[key], env[key])
  }
}

test('preflight stays offline and keeps both streams private on failure', (t) => {
  const env = runner(t)
  env.PING_PUBLIC_REPORT_PATH = 'must not reach preflight'
  const status = preflight(env, (command, args, options) => {
    assert.equal(command, 'build/offline')
    assert.deepEqual(args, ['build/ping', 'preflight'])
    checkPrivateChild(env, options)
    assert.equal(options.env.PING_PUBLIC_REPORT_PATH, undefined)
    writeFileSync(options.stdio[2], 'private diagnostic')
    return { status: 3 }
  })
  assert.equal(status, 3)
  const path = join(directory(env), 'production-preflight.log')
  assert.equal(permissions(directory(env)), 0o700)
  assert.equal(permissions(path), 0o600)
  assert.equal(read(path), 'private diagnostic')
  assert.ok(!existsSync(env.GITHUB_STEP_SUMMARY))
})

function simulate(env, expected, exit, render) {
  const calls = []
  let summary = ''
  const run = (command, args, options) => {
    calls.push(command)
    if (command === 'build/ping') {
      checkPrivateChild(env, options)
      assert.deepEqual(args, ['dashboard', ...expected])
      const report = options.env.PING_PUBLIC_REPORT_PATH
      assert.equal(permissions(report), 0o600)
      assert.equal(read(report), '')
      writeFileSync(report, 'private event stream')
      writeFileSync(options.stdio[1], 'private messages')
      return exit
    }
    assert.equal(command, 'build/offline')
    assert.deepEqual(args, ['build/ci-report'])
    assert.equal(read(options.stdio[0]), 'private event stream')
    assert.deepEqual(options.env, { PATH: env.PATH })
    return render
  }
  const status = update(env, run, (text) => {
    summary += text
  })
  assert.deepEqual(calls, ['build/ping', 'build/offline'])
  assert.equal(summary, render.stdout ?? '')
  assert.equal(read(join(directory(env), 'dashboard-update.log')), 'private messages')
  if (summary) assert.equal(read(env.GITHUB_STEP_SUMMARY), summary)
  else assert.ok(!existsSync(env.GITHUB_STEP_SUMMARY))
  return status
}

test('fresh acquisition uses durable sync and renders only the accepted summary', (t) => {
  const env = runner(t)
  assert.equal(
    preflight(env, () => ({ status: 0 })),
    0,
  )
  assert.equal(
    simulate(
      env,
      ['--durable-sync'],
      { status: 0 },
      { status: 0, stdout: 'Ping report: Ranked jobs 12\n' },
    ),
    0,
  )
})

test('resume is a single literal argument, and rendering preserves the command failure', (t) => {
  const env = runner(t)
  env.PING_RESUME_SCAN_ID = 'invalid --audit $(echo example)'
  const code = simulate(
    env,
    ['--resume-sync', env.PING_RESUME_SCAN_ID],
    { status: 2 },
    { status: 0, stdout: 'safe prefix\n' },
  )
  assert.equal(code, 2)
})

test('renderer failure or signal cannot report successful publication', (t) => {
  for (const render of [
    { status: 1, stdout: 'accepted prefix\n' },
    { status: null, signal: 'SIGTERM' },
    { error: new Error('spawn failed') },
  ]) {
    const env = runner(t)
    assert.equal(simulate(env, ['--durable-sync'], { status: 0 }, render), 1)
  }
})

test('cleanup tolerates partial failure and preserves unrelated runner files', (t) => {
  const env = runner(t)
  cleanup(env)
  prepare(env)
  preflight(env, () => ({ status: 0 }))
  simulate(env, ['--durable-sync'], { status: 1 }, { status: 1 })
  writeFileSync(env.PING_ACQUISITION_RECEIPTS, 'synthetic')
  writeFileSync(join(directory(env), 'unrelated'), 'keep')
  cleanup(env)
  cleanup(env)
  assert.deepEqual(readdirSync(directory(env)), ['unrelated'])
  assert.ok(!existsSync(env.GOOGLE_CREDENTIALS_PATH))
  assert.ok(!existsSync(env.PING_ACQUISITION_RECEIPTS))
  assert.ok(existsSync(env.GITHUB_ENV))
})

test('private paths cannot overwrite or remove another directory through a link', (t) => {
  const env = runner(t)
  const target = join(env.RUNNER_TEMP, 'other')
  mkdirSync(target, { mode: 0o700 })
  const log = join(target, 'dashboard-update.log')
  writeFileSync(log, 'keep')
  symlinkSync(target, directory(env))
  assert.throws(() => update(env, assert.fail), /Unsafe/)
  assert.throws(() => cleanup(env), /Unsafe/)
  assert.equal(read(log), 'keep')
})

test('only manual dispatch can start dashboard acquisition or resume a sync', () => {
  const workflow = readFileSync(
    new URL('../../.github/workflows/hourly-job-radar.yml', import.meta.url),
    'utf8',
  )
  const triggers = workflow.match(/^on:\n((?:[ \t].*\n|\n)+)/m)?.[1]
  assert.deepEqual(triggers?.match(/^  \S.*$/gm), ['  workflow_dispatch:'])
  assert.match(workflow, /PING_RESUME_SCAN_ID: \$\{\{ inputs\.resume_scan_id \}\}/)
  assert.match(workflow, /run: node cmd\/tools\/dashboard-ci\.mjs update/)
  const offline = readFileSync(new URL('../../.github/workflows/offline.yml', import.meta.url), 'utf8')
  assert.match(offline, /^  pull_request:/m)
  assert.match(offline, /^  push:/m)
  assert.match(offline, /run: node cmd\/tools\/verify\.mjs/)
  assert.doesNotMatch(offline, /secrets\.|dashboard-ci\.mjs update/)
})
