import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { fileURLToPath } from 'node:url'
import test from 'node:test'
import { createCollector } from './worker.mjs'

const script = fileURLToPath(new URL('./worker.mjs', import.meta.url))
const request = {
  v: 1,
  id: '1',
  op: 'render',
  args: {
    url: 'https://example.test/jobs',
    hosts: ['example.test'],
    session: 'source1',
    selector: 'a.job',
    scrollSteps: 0,
    timeoutMs: 3000,
    maxBytes: 3000000,
    budget: 2,
  },
}

async function run(worker, args = {}, op = 'render') {
  const out = []
  await worker.run({ ...request, op, args: { ...request.args, ...args } }, (f) => out.push(f))
  const result = out.pop()
  assert.equal(result.type, 'result')
  assert.equal(result.requests, out.length)
  assert.equal(result.id, '1')
  out.forEach((frame, i) => assert.deepEqual(frame, { v: 1, id: '1', type: 'dispatch', ordinal: i + 1 }))
  return result
}

test('invalid addresses and bounds fail before launch', async () => {
  let launches = 0
  const worker = createCollector({
    launch: () => {
      launches++
    },
  })
  for (const args of [
    { url: 'http://example.test' },
    { url: 'https://other.test' },
    { url: 'https://example.test/login' },
    { url: 'https://user:pass@example.test' },
    { selector: '' },
    { timeoutMs: 30001 },
    { scrollSteps: 4 },
    { maxBytes: 3000001 },
    { budget: 0 },
    { session: '' },
  ]) {
    const reply = await run(worker, args)
    assert.equal(reply.error.code, 'invalid_request')
    assert.equal(reply.actions, 0)
  }
  assert.equal(launches, 0)
})

test('worker keeps protocol stdout clean and rejects damaged frames', () => {
  const input = JSON.stringify({ v: 1, op: 'unknown', id: 'unknown', args: { session: 'test' } })
  const invoke = (data) =>
    spawnSync(process.execPath, [script], { input: data, timeout: 8000, encoding: 'utf8' })
  const ok = invoke(input + '\n' + input + '\n')
  assert.equal(ok.status, 0)
  assert.equal(ok.stderr, '')
  assert.equal(ok.stdout.trim().split('\n').length, 2)
  assert.ok(
    ok.stdout
      .trim()
      .split('\n')
      .every((s) => JSON.parse(s).error.code === 'invalid_request'),
  )
  for (const data of ['{}\n', 'broken\n', input, 'x'.repeat(1024 * 1024 + 1) + '\n']) {
    const child = invoke(data)
    assert.equal(child.status, 2)
    assert.equal(child.stdout, '')
    assert.match(child.stderr, /Invalid input/)
  }
})

test('context isolation, rendered DOM, blocked resources and action accounting', async (t) => {
  const seen = []
  const worker = createCollector({
    route: (route) => {
      const path = new URL(route.request().url()).pathname
      seen.push(path)
      return route.fulfill({
        contentType: 'text/html',
        body: `<!doctype html><html><head><title>Example</title></head><body>
          <img src="/blocked.png"><div id="root"></div>
          <script>
            document.querySelector('#root').innerHTML = '<a class="job">' + (localStorage.seen || 'fresh') + '</a>'
            localStorage.seen = 'returning'
          </script>
        </body></html>`,
      })
    },
  })
  t.after(() => worker.close())
  const first = await run(worker, { scrollSteps: 1 })
  assert.equal(first.ok, true, JSON.stringify(first.error))
  assert.match(first.data.html, /class="job">fresh/)
  assert.equal(first.requests, 1)
  assert.equal(first.actions, 2)
  const second = await run(worker)
  assert.match(second.data.html, /class="job">returning/)
  assert.equal((await run(worker)).error.code, 'limit')
  assert.equal((await run(worker, {}, 'release')).ok, true)
  assert.match((await run(worker)).data.html, /class="job">fresh/)
  assert.deepEqual(seen, ['/jobs', '/jobs', '/jobs'])
})

test('selector timeout, provider hold, navigation change, scroll and payload caps', async (t) => {
  const worker = createCollector({
    route: (route) => {
      const path = new URL(route.request().url()).pathname
      if (path === '/hold') return route.fulfill({ status: 429 })
      const body =
        path === '/navigate'
          ? '<script>location.href="https://other.test/login"</script>'
          : '<html><a class="job">Intern</a></html>'
      return route.fulfill({ contentType: 'text/html', body })
    },
  })
  t.after(() => worker.close())
  const small = await run(worker, { maxBytes: 3 })
  assert.equal(small.error.code, 'limit')
  const cap = await run(worker, { scrollSteps: 1, budget: 1 })
  assert.equal(cap.error.code, 'limit')
  assert.equal(cap.actions, 1)
  const hold = await run(worker, { session: 'hold', url: 'https://example.test/hold' })
  assert.equal(hold.status, 429)
  assert.equal(hold.error.retryable, true)
  const bad = await run(worker, { session: 'redirect', url: 'https://example.test/navigate', timeoutMs: 700 })
  assert.equal(bad.error.code, 'identity')
  const timeout = await run(worker, { session: 'selector', selector: '#unknown', timeoutMs: 400 })
  assert.equal(timeout.error.code, 'timeout')
  assert.equal(timeout.error.phase, 'selector')
  assert.equal(timeout.error.retryable, false)
})
