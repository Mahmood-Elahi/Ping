import assert from 'node:assert/strict'
import { execFileSync, spawnSync } from 'node:child_process'
import { mkdtempSync, rmSync, symlinkSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import test from 'node:test'
import { blobs, findings } from './check-secrets/scan.mjs'

const sample = 'A'.repeat(25)
const key = '-----BEGIN ' + 'PRIVATE KEY-----'
const shapes = {
  google_api_key: 'AIza' + sample,
  private_key: key,
  github_token: 'ghp_' + sample,
  aws_access_key: 'AKIA' + sample,
  slack_token: 'xoxb-' + sample,
  openai_key: 'sk-' + sample,
  tavily_key: 'tvly-' + sample,
  oauth_access_token: 'ya29.' + sample,
  jwt: 'eyJ' + [sample, sample, sample].join('.'),
  credentialed_url: 'https://' + 'user:' + sample + '@example.invalid',
}

test('reports only the path, credential shape and count', () => {
  for (const [name, example] of Object.entries(shapes)) {
    const input = Buffer.from(example + '\n' + example)
    const result = findings('::x\n##[warning]', input)
    assert.deepEqual(result, [`finding "_x\\n_warning]" ${name}=2`])
    assert.deepEqual(findings('binary', Buffer.concat([Buffer.from([0]), input])), [])
  }
})

test('binary and file-size limits are measured in bytes', () => {
  const data = Buffer.alloc(8 * 1024 * 1024 + 1, 32)
  data.write(shapes.github_token)
  assert.deepEqual(findings('oversized', data), [])
  assert.equal(findings('exact', data.subarray(0, -1)).length, 1)
  data[4096] = 0
  assert.equal(findings('late null', data.subarray(0, 8192)).length, 1)
  data[4095] = 0
  assert.deepEqual(findings('early null', data.subarray(0, 8192)), [])
})

test('historical test exemption is specific to path, marker and finding type', () => {
  const path = 'history:tests/test_google_sheets_publisher.py'
  const data = Buffer.from(
    [key, 'PRIVATEKEYMATERIALSHOULDNEVERAPPEAR', shapes.github_token].join('\n'),
  )
  assert.deepEqual(findings(path, data), [`finding "${path}" github_token=1`])
  assert.equal(findings(path.slice(8), data).length, 2)
  assert.equal(findings(path, Buffer.from(key)).length, 1)
})

function batch(id, type, value) {
  return Buffer.from(`${id} ${type} ${Buffer.byteLength(value)}\n${value}\n`)
}

test('history respects byte counts across arbitrary chunk boundaries', async () => {
  const paths = new Map([
    ['aa', ''],
    ['bb', 'a b'],
    ['cc', 'empty'],
    ['dd', 'other'],
  ])
  const content = 'Québec\nbb blob 99\n\n'
  const stream = Buffer.concat([
    batch('aa', 'tree', shapes.github_token),
    batch('bb', 'blob', content),
    batch('cc', 'blob', ''),
    batch('dd', 'commit', key),
  ])
  for (const width of [1, 3, 13, 256]) {
    const chunks = []
    for (let i = 0; i < stream.length; i += width) chunks.push(stream.subarray(i, i + width))
    const rows = await Array.fromAsync(blobs(chunks, paths))
    assert.deepEqual(rows, [
      { path: 'a b', data: Buffer.from(content) },
      { path: 'empty', data: Buffer.alloc(0) },
    ])
  }
})

test('large history objects are skipped without losing the next header', async () => {
  const paths = new Map([
    ['aa', 'large'],
    ['bb', 'small'],
  ])
  const chunks = [
    Buffer.from('aa blob 8388609\n'),
    Buffer.alloc(8388609),
    Buffer.from('\n'),
    batch('bb', 'blob', 'ok'),
  ]
  const rows = await Array.fromAsync(blobs(chunks, paths))
  assert.deepEqual(rows, [{ path: 'small', data: Buffer.from('ok') }])
})

test('invalid, missing, reordered or surplus objects fail the scan', async () => {
  const paths = new Map([['aa', 'example']])
  for (const input of [
    '',
    'aa missing\n',
    'aa blob -1\n',
    'aa blob 0\n',
    'aa blob 4\na\n',
    'aa blob 1\nx!',
    'aa blob 9007199254740992\n',
    'bb blob 0\n\n',
    'aa blob 0\n\naa blob 0\n\n',
    'x'.repeat(129),
  ]) {
    await assert.rejects(Array.fromAsync(blobs([Buffer.from(input)], paths)))
  }
})

function fixture(t) {
  const cwd = mkdtempSync(join(tmpdir(), 'ping check '))
  t.after(() => rmSync(cwd, { recursive: true, force: true }))
  const env = { PATH: process.env.PATH, HOME: cwd, GIT_CONFIG_NOSYSTEM: '1' }
  const options = { cwd, env, encoding: 'utf8' }
  const git = (...args) => execFileSync('git', args, options)
  const run = (...args) => {
    const result = spawnSync(
      process.execPath,
      [resolve('cmd/tools/check-secrets/scan.mjs'), ...args],
      options,
    )
    assert.ifError(result.error)
    assert.doesNotMatch(result.stdout + result.stderr, new RegExp(sample))
    return result
  }
  const write = (name, value) => writeFileSync(join(cwd, name), value)
  return { cwd, git, run, write }
}

test('check the working tree, respecting tracked, deleted, ignored and symlink paths', (t) => {
  const { cwd, git, run, write } = fixture(t)
  git('init', '--quiet')
  write('.gitignore', 'ignored\n')
  write('ignored', key)
  symlinkSync('ignored', join(cwd, 'link'))
  write('removed', key)
  git('add', 'removed')
  rmSync(join(cwd, 'removed'))
  write('with spaces\n::path', shapes.google_api_key)
  assert.equal(run('--tracked').status, 0)
  const failure = run()
  assert.equal(failure.status, 1)
  assert.equal(failure.stdout, 'finding "with spaces\\n_path" google_api_key=1\n')
  git('add', 'with spaces\n::path')
  assert.equal(run('--tracked').status, 1)
  write('with spaces\n::path', 'clean')
  assert.equal(run('--tracked').stdout, 'public-release secret scan passed\n')
})

test('Git failures never emit private diagnostics', (t) => {
  const { run } = fixture(t)
  const failure = run('--tracked')
  assert.equal(failure.status, 2)
  assert.equal(failure.stdout, '')
  assert.equal(failure.stderr, 'secret scan could not finish\n')
})

test('history uses only reachable objects in an isolated fixture repository', (t) => {
  const { git, run, write } = fixture(t)
  git('init', '--quiet')
  write('synthetic', key)
  const id = git('hash-object', '-w', 'synthetic').trim()
  write('synthetic', 'clean')
  assert.equal(run('--history').status, 0)
  git('update-ref', 'refs/tags/synthetic', id)
  const result = run('--history')
  assert.equal(result.status, 1)
  assert.equal(result.stdout, 'finding "history:" private_key=1\n')
})
