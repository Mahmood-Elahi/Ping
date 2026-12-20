import assert from 'node:assert/strict'
import test from 'node:test'
import { goResults, nodeResults } from './verify.mjs'

function go(...events) {
  return (
    events.map(([Package, Action, Test]) => JSON.stringify({ Package, Action, Test })).join('\n') +
    '\n'
  )
}

test('Go summaries handle interleaved packages, skipped packages and subtests', () => {
  const log = go(
    ['ping', 'start'],
    ['ping', 'run', 'TestA'],
    ['cli', 'start'],
    ['cli', 'skip'],
    ['ping', 'run', 'TestA/one'],
    ['ping', 'pause', 'TestA/one'],
    ['ping', 'run', 'TestA/two'],
    ['ping', 'skip', 'TestA/two'],
    ['ping', 'cont', 'TestA/one'],
    ['ping', 'pass', 'TestA/one'],
    ['ping', 'pass', 'TestA'],
    ['ping', 'pass'],
  )
  assert.deepEqual(goResults(log), { passed: 2, skipped: 1 })
})

test('package-only passes or a truncated stream do not prove Go tests completed', () => {
  const start = go(['ping', 'start'], ['ping', 'run', 'Test'])
  const complete = start + go(['ping', 'pass', 'Test'], ['ping', 'pass'])
  for (const input of [
    go(['ping', 'start'], ['ping', 'pass']),
    start + go(['ping', 'pass', 'Test']),
    start + go(['ping', 'pass']),
    complete + go(['cli', 'start'], ['cli', 'fail']),
    complete + go(['cli', 'pass', 'Skipped']),
    complete + '{"Action":',
    complete + '{}\n',
  ]) {
    assert.throws(() => goResults(input))
  }
})

const files = ['internal/review/worker.test.mjs', 'internal/browser/worker.test.mjs']
const summary = [
  '1..3',
  '# tests 3',
  '# suites 0',
  '# pass 2',
  '# fail 0',
  '# cancelled 0',
  '# skipped 1',
  '# todo 0',
].join('\n')

test('TAP summaries separate passes from skips and discard elapsed time', () => {
  const tap =
    'TAP version 13\n# Subtest: handles errors\nok 1 - handles errors\n' +
    summary +
    '\n# duration_ms 503\n'
  assert.deepEqual(nodeResults(tap, files), { passed: 2, skipped: 1, todo: 0 })
})

test('an IPC failure can appear as a file-only pass in TAP', () => {
  for (const file of [files[0], '/checkout/' + files[1]]) {
    const placeholder = `# Subtest: ${file}\nok 1 - ${file}\n`
    assert.throws(() => nodeResults(placeholder + summary, files), /No tests executed/)
  }
})

test('missing, failed, cancelled or inconsistent Node summaries stop verification', () => {
  for (const text of [
    '',
    'not ok 1 - failed\n' + summary,
    summary.replace('# pass 2', '# pass 0'),
    summary.replace('# tests 3', '# tests 4'),
    summary.replace('# fail 0', '# fail 1'),
    summary.replace('# cancelled 0', '# cancelled 1'),
    summary.replace('# skipped 1', ''),
  ]) {
    assert.throws(() => nodeResults(text, files))
  }
})
