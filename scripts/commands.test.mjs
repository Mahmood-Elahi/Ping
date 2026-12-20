// Exercise the actual CLI and its Node worker from a clean working directory.
import assert from 'node:assert/strict'
import { execFileSync, spawnSync } from 'node:child_process'
import { randomUUID } from 'node:crypto'
import { mkdtempSync, readFileSync, readdirSync, rmSync, symlinkSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { after, before, test } from 'node:test'

const dir = mkdtempSync(join(tmpdir(), 'ping cli '))
const bin = join(dir, 'bin')
const binary = join(bin, 'ping')
const checkout = ['browser', 'config', 'review', 'scripts']
before(() => {
  execFileSync(
    'go',
    ['build', '-o', bin + '/', './cmd/ping', './cmd/ci-report', './cmd/check-secrets'],
    {
      env: { ...process.env, GOPROXY: 'off', GOTOOLCHAIN: 'local', GOTELEMETRY: 'off' },
    },
  )
  for (const name of checkout) symlinkSync(resolve(name), join(dir, name), 'dir')
})
after(() => rmSync(dir, { recursive: true, force: true }))

function invoke(args, status = 0, extra = {}) {
  const result = spawnSync(binary, args, {
    cwd: dir,
    encoding: 'utf8',
    timeout: 15000,
    env: {
      PATH: process.env.PATH,
      HOME: dir,
      PING_ACQUISITION_RECEIPTS: 'receipts.jsonl',
      PING_PUBLIC_REPORT_PATH: 'public.jsonl',
      PING_WORKDAY_ADAPTIVE_SCHEDULER: 'true',
      ...extra,
    },
  })
  assert.ifError(result.error)
  assert.equal(result.status, status, JSON.stringify(args) + ' ' + result.stderr)
  return result
}

function dry(mode, ...args) {
  const { stdout, stderr } = invoke([mode, ...args, '--dry-run'])
  assert.equal(stderr, '')
  const plan = JSON.parse(stdout)
  assert.equal(plan.network_requests, 0)
  assert.equal(plan.writes, 0)
  assert.equal(plan.dry_run, true)
  assert.equal(plan.mode, mode)
  assert.deepEqual(readdirSync(dir).sort(), [...checkout, 'bin'].sort())
  return plan
}

test('help and usage errors remain distinguishable by callers', () => {
  const banner = invoke(['--help'])
  assert.match(banner.stderr, /Ping — New roles\. Less noise\./)
  assert.equal(banner.stdout, '')
  assert.match(invoke([], 2).stderr, /command required/)
  for (const name of ['search', 'linkedin', 'dashboard', 'student', 'retention']) {
    const result = invoke([name, '--help'])
    assert.match(result.stderr, new RegExp('Usage of ' + name))
  }
})

test('offline validation uses the production registry and exact mappings', () => {
  const report = JSON.parse(invoke(['validate']).stdout)
  assert.equal(report.network_requests, 0)
  assert.equal(report.configured_sources, 533)
  assert.equal(report.active_sources, 532)
  assert.equal(report.active_platforms, 41)
  assert.equal(report.discovery_only, 27)
  assert.equal(report.reviewed_adapters, 43)
  assert.equal(report.parent_mappings, 5)
  assert.equal(report.parked, 1)
})

const database = ['SUPABASE_URL', 'SUPABASE_SERVICE_ROLE_KEY']
const sheets = ['GOOGLE_SHEET_ID', 'GOOGLE_CREDENTIALS_PATH']
const date = '2026-01-01T00:00:00+00:00'

test('dashboard and student plans respect persistence and profile options', () => {
  const dashboard = dry('dashboard', '--as-of', date)
  assert.deepEqual(dashboard.required_environment, [...database, ...sheets])
  assert.equal(dashboard.candidate_profile, 'config/candidate_profile.yaml')
  assert.equal(dashboard.freshness, 'config/freshness.yaml')
  const student = dry('student', '--as-of', date, '--include-new-grad')
  assert.deepEqual(student.required_environment, database)
  assert.equal(student.include_new_grad, false)
  assert.deepEqual(student.scrapers, ['company_careers'])
  const disabled = dry('dashboard', '--skip-sheets', '--no-candidate-profile', '--no-freshness')
  assert.deepEqual(disabled.required_environment, database)
  assert.equal(disabled.candidate_profile, '')
  assert.equal(disabled.freshness, '')
  const places = ['Canada', 'United States', 'Remote']
  const audit = dry('dashboard', '--audit', '--locations', ...places)
  assert.deepEqual(audit.locations, places)
  assert.equal(audit.audit, true)
  assert.deepEqual(audit.required_environment, [])
})

test('variadic search and aliases divide the budget once per distinct scraper', () => {
  const plan = dry(
    'search',
    'software',
    '--max-jobs',
    '7',
    '--scrapers',
    'linkedin',
    'company_careers',
    'linkedin',
    '--locations',
    'Canada',
    'Remote',
  )
  assert.deepEqual(plan.locations, ['Canada', 'Remote'])
  assert.deepEqual(plan.scrapers, ['linkedin', 'company_careers'])
  assert.equal(plan.max_jobs, 3)
  assert.deepEqual(plan.required_environment, [])
  const alias = dry(
    'search',
    'engineer',
    '-l',
    'Calgary',
    '-l',
    'Toronto',
    '-m',
    '5',
    '-e',
    'senior',
    '-t',
    'contract',
  )
  assert.deepEqual(alias.locations, ['Calgary', 'Toronto'])
  assert.deepEqual(alias.scrapers, ['linkedin'])
  assert.equal(alias.max_jobs, 5)
})

test('LinkedIn search and single job plans never launch a browser', () => {
  const plan = dry('linkedin', 'software', 'Canada', '--browser', 'webkit', '--headless')
  assert.equal(plan.configured_companies, 0)
  assert.deepEqual(plan.locations, ['Canada'])
  assert.deepEqual(
    dry('linkedin', '--job-url', 'https://www.linkedin.com/jobs/view/123/').scrapers,
    ['linkedin'],
  )
})

test('invalid or conflicting recovery options stop at argument parsing', () => {
  const resume = ['--resume-sync', randomUUID()]
  for (const args of [
    ['--resume-sync', 'bad'],
    [...resume, '--audit'],
    [...resume, '--as-of', date],
    ['--durable-sync', '--dry-run'],
    ['--durable-sync', ...resume],
    ['--as-of', '2026-01-01'],
  ]) {
    assert.equal(invoke(['dashboard', ...args], 2).stdout, '')
  }
})

test('reject unsupported commands, ambiguous inputs and unsafe bounds', () => {
  for (const args of [
    ['student', '--max-jobs', '0'],
    ['student', '--locations'],
    ['search', 'software', '--scrapers', 'bad'],
    ['search', '  '],
    ['linkedin', '--job-url', 'https://other.invalid/jobs/view/123/'],
    ['linkedin', 'software', 'Canada', '--max-pages', '1001'],
    ['linkedin', 'software', 'Canada', '--timeout', '0'],
    ['linkedin', 'software', 'Canada', '--browser', 'invalid'],
    ['retention', '--execute'],
    ['retention', '--batch-size', '5001'],
  ]) {
    const { stdout, stderr } = invoke(args, 2)
    assert.equal(stdout, '')
    assert.match(stderr, /Ping:/)
  }
})

test('missing profile and malformed profile stop before opening stores', (t) => {
  const invalid = join(dir, 'invalid.yaml')
  writeFileSync(invalid, 'candidate_profile: []\n')
  t.after(() => rmSync(invalid))
  for (const path of ['absent.yaml', invalid]) {
    const { stdout, stderr } = invoke(['dashboard', '--dry-run', '--candidate-profile', path], 1)
    assert.equal(stdout, '')
    assert.match(stderr, /Ping:/)
  }
  assert.deepEqual(readdirSync(dir).sort(), [...checkout, 'bin', 'invalid.yaml'].sort())
})

test('preflight accepts synthetic credentials offline and fails closed on missing files', (t) => {
  const file = join(dir, 'account.json')
  t.after(() => rmSync(file))
  const env = {
    SUPABASE_URL: 'https://database.invalid',
    SUPABASE_SERVICE_ROLE_KEY: 'private-test-value',
    GOOGLE_SHEET_ID: 'fixture',
    GOOGLE_CREDENTIALS_PATH: file,
  }
  const missing = invoke(['preflight'], 1, env)
  assert.doesNotMatch(missing.stderr, /private-test-value/)
  writeFileSync(
    file,
    JSON.stringify({
      type: 'service_account',
      client_email: 'test@example.invalid',
      private_key: 'synthetic',
    }),
  )
  assert.match(invoke(['preflight'], 0, env).stdout, /preflight passed/)
})

function ciReport(input, status = 0) {
  const result = spawnSync(join(bin, 'ci-report'), [], {
    cwd: dir,
    input,
    encoding: 'utf8',
    timeout: 15000,
    env: { PATH: process.env.PATH, HOME: dir, NODE_OPTIONS: '--invalid-private-option' },
  })
  assert.ifError(result.error)
  assert.equal(result.status, status, result.stderr)
  assert.doesNotMatch(result.stdout + result.stderr, /private|::|##\[/)
  return result
}

test('CI launcher binds the renderer to exact configured names and adapters', () => {
  const company = {
    v: 1,
    type: 'company',
    name: 'Airbnb',
    status: 'complete',
    jobs_fetched: 12,
    jobs_retained: 3,
    detail: 'private upstream message',
  }
  const failure = {
    v: 1,
    type: 'source_failure',
    name: company.name,
    evidence: {
      adapter: 'greenhouse',
      stage: 'listing',
      detail: 'http_failure',
      message: 'private error',
    },
  }
  const events = [
    company,
    { ...company, name: 'airbnb' },
    { ...company, name: 'private' },
    { ...company, name: '::warning::' },
    failure,
    { ...failure, evidence: { ...failure.evidence, adapter: 'workday' } },
    { v: 1, type: 'stage', stage: 'job_ranking', status: 'succeeded' },
  ]
  const result = ciReport(events.map((event) => JSON.stringify(event)).join('\n') + '\n')
  assert.equal(result.stderr, '')
  assert.deepEqual(result.stdout.trimEnd().split('\n'), [
    'Ping report: Company "Airbnb" complete fetched=12 retained=3',
    'Ping report: Source failure "Airbnb" greenhouse listing http_failure',
    'Ping report: Stage job_ranking succeeded',
  ])
})

test('CI launcher preserves validated events before a truncated or oversized record', () => {
  const first = JSON.stringify({ v: 1, type: 'ranking_summary', final_ranked_jobs: 5 }) + '\n'
  for (const tail of ['{"private":', 'private'.repeat(1000)]) {
    const result = ciReport(first + tail, 1)
    assert.equal(result.stdout, 'Ping report: Ranked jobs 5\n')
    assert.equal(result.stderr, 'CI report incomplete\n')
  }
  const empty = ciReport('', 1)
  assert.equal(empty.stdout, '')
  assert.equal(empty.stderr, 'CI report incomplete\n')
})

test('embedded credential checker works outside the checkout and propagates exit codes', (t) => {
  const cwd = mkdtempSync(join(tmpdir(), 'ping scanner '))
  t.after(() => rmSync(cwd, { recursive: true, force: true }))
  const env = {
    PATH: process.env.PATH,
    HOME: cwd,
    GIT_CONFIG_NOSYSTEM: '1',
    NODE_OPTIONS: '--invalid-private-option',
  }
  const options = { env, cwd, encoding: 'utf8' }
  function check(status, ...flags) {
    const result = spawnSync(join(bin, 'check-secrets'), flags, options)
    assert.ifError(result.error)
    assert.equal(result.status, status, result.stderr)
    assert.doesNotMatch(result.stdout + result.stderr, /private-option|A{20}/)
    return result
  }
  assert.equal(check(2, '--tracked').stderr, 'secret scan could not finish\n')
  execFileSync('git', ['init', '--quiet'], options)
  writeFileSync(join(cwd, 'synthetic'), 'ghp_' + 'A'.repeat(25))
  assert.equal(check(0, '--tracked').stdout, 'public-release secret scan passed\n')
  assert.equal(check(1).stdout, 'finding "synthetic" github_token=1\n')
  execFileSync('git', ['add', 'synthetic'], options)
  assert.equal(check(1, '-tracked=true').stdout, 'finding "synthetic" github_token=1\n')
  assert.equal(check(2, 'unexpected').stderr, 'secret scan could not finish\n')
})

test('a custom RE2 profile validates offline without changing the default configuration', (t) => {
  const path = join(dir, 'profile.yaml')
  const source = readFileSync(join(dir, 'config', 'candidate_profile.yaml'), 'utf8')
  const pattern = '(?:AI|ML)'
  assert.ok(source.includes(pattern))
  const validate = (expression) => {
    writeFileSync(path, source.replace(pattern, expression))
    return ['student', '--dry-run', '--candidate-profile', path]
  }
  t.after(() => rmSync(path))
  const result = invoke(validate(String.raw`(?i:AI|ML)`))
  assert.equal(JSON.parse(result.stdout).candidate_profile, path)
  const invalid = invoke(validate('(?i:AI|ML'), 1)
  assert.equal(invalid.stdout, '')
  assert.match(invalid.stderr, /invalid patterns/)
  assert.equal(readFileSync(join(dir, 'config', 'candidate_profile.yaml'), 'utf8'), source)
})
