// Run from the checkout root after installing the locked modules and Chromium.
import { closeSync, openSync, readFileSync, readdirSync } from 'node:fs'
import { spawnSync } from 'node:child_process'

const env = { ...process.env, GOPROXY: 'off', GOTOOLCHAIN: 'local', GOTELEMETRY: 'off' }

function execute(command, args, stdout = 'inherit') {
  const child = spawnSync(command, args, {
    stdio: ['ignore', stdout, 'inherit'],
    env,
    encoding: 'utf8',
  })
  if (child.error) throw child.error
  if (child.status !== 0)
    throw new Error(`${command} ${args.join(' ')} failed (${child.signal ?? child.status})`)
  return child.stdout
}

/** The only command outside the socket filter builds the filter itself. */
function offline(command, args, stdout) {
  return execute('build/offline', [command, ...args], stdout)
}

/** Reject incomplete Go output even if a wrapper swallowed the exit code. */
export function goResults(text) {
  const pending = new Set()
  let passed = 0
  let skipped = 0
  for (const line of text.trim().split('\n')) {
    const { Action, Package, Test } = JSON.parse(line)
    if (!Package || !Action) throw new Error('Invalid Go test record')
    const key = Test ? Package + '/' + Test : Package
    switch (Action) {
      case 'run':
      case 'start':
        pending.add(key)
        break
      case 'skip':
      case 'pass':
        if (!pending.delete(key)) throw new Error('Unexpected Go result for ' + key)
        if (Test) {
          if (Action === 'pass') passed++
          else skipped++
        }
        break
      case 'fail':
      case 'build-fail':
        throw new Error('Go failure in ' + key)
    }
  }
  if (pending.size) throw new Error('Incomplete Go results for ' + [...pending].join(', '))
  if (!passed) throw new Error('No passing Go tests')
  return { passed, skipped }
}

/** Node can report an empty file as a successful subtest when child IPC
 * fails. Require real test results from each explicitly discovered suite.
 */
export function nodeResults(tap, files) {
  const summary = {}
  for (const line of tap.split('\n')) {
    if (line.startsWith('not ok ')) throw new Error('Node test failure')
    if (line.startsWith('# Subtest: ')) {
      const name = line.slice('# Subtest: '.length)
      if (files.some((file) => name === file || name.endsWith('/' + file)))
        throw new Error('No tests executed in ' + name)
    }
    const row = /^# (tests|pass|fail|cancelled|skipped|todo) (\d+)$/.exec(line)
    if (row) summary[row[1]] = Number(row[2])
  }
  const { tests, pass, fail, cancelled, skipped, todo } = summary
  if (
    !(pass > 0) ||
    fail !== 0 ||
    cancelled !== 0 ||
    tests !== pass + skipped + todo ||
    tests < files.length
  ) {
    throw new Error('Missing or unsuccessful Node test results')
  }
  return { passed: pass, skipped, todo }
}

function testLog(name, command, args) {
  const path = 'build/' + name
  const fd = openSync(path, 'w')
  try {
    offline(command, args, fd)
  } catch (error) {
    const lines = readFileSync(path, 'utf8').trim().split('\n')
    console.error(lines.slice(-80).join('\n'))
    throw error
  } finally {
    closeSync(fd)
  }
  return readFileSync(path, 'utf8')
}

function verify() {
  execute('go', ['build', '-o', 'build/offline', './cmd/offline'])
  offline('go', ['mod', 'verify'])
  offline('go', ['mod', 'tidy', '-diff'])
  const changed = offline('gofmt', ['-l', 'cmd', 'internal'], 'pipe')
  if (changed) throw new Error('gofmt required for\n' + changed)
  offline('go', ['vet', './...'])
  offline('go', ['build', './...'])
  offline('go', ['build', '-o', 'build/', './cmd/...'])
  offline('build/check-secrets', ['--tracked'])
  offline('build/ping', ['validate'])
  offline('build/ping', ['dashboard', '--dry-run'])
  const files = []
  for (const dir of ['browser', 'review', 'scripts', 'cmd']) {
    for (const name of readdirSync(dir, { recursive: true }).sort()) {
      if (!name.endsWith('.mjs')) continue
      const path = dir + '/' + name
      offline(process.execPath, ['--check', path])
      if (name.endsWith('.test.mjs')) files.push(path)
    }
  }
  if (!files.length) throw new Error('No Node test files')
  const go = goResults(
    testLog('go-test.jsonl', 'go', ['test', '-race', '-count=1', '-json', './...']),
  )
  console.log(`${go.passed} Go tests and subtests passed, ${go.skipped} skipped`)
  const tap = testLog('node-test.tap', process.execPath, [
    '--test',
    '--test-reporter=tap',
    ...files,
  ])
  process.stdout.write(tap)
  const node = nodeResults(tap, files)
  console.log(`${node.passed} Node tests passed, ${node.skipped} skipped, ${node.todo} todo`)
}

if (import.meta.main) {
  try {
    verify()
  } catch (error) {
    console.error(error.message)
    process.exitCode = 1
  }
}
