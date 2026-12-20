import test from 'node:test'
import assert from 'node:assert/strict'
import { createCollector } from './worker.mjs'

const base = 'https://www.linkedin.com'
const setup = { headless: true, browser: 'chromium', timeoutMs: 2500, proxy: '', private: true }

async function call(worker, op, args = {}) {
  const frames = []
  await worker.run({ v: 1, id: 'a', op, args: { session: 'local', ...args } }, (f) =>
    frames.push(f),
  )
  const result = frames.pop()
  assert.equal(result.requests, frames.length)
  assert.equal(result.type, 'result')
  assert.equal(JSON.stringify(result).includes('synthetic-secret'), false)
  return result
}

test('LinkedIn validates settings and authenticated sessions before job navigation', async () => {
  const worker = createCollector({ credentials: () => assert.fail('opened invalid session') })
  assert.equal(
    (await call(worker, 'linkedin_job', { url: base + '/jobs/view/1/' })).error.code,
    'blocked',
  )
  for (const override of [{ timeoutMs: -1 }, { browser: 'other' }, { private: null }]) {
    assert.equal(
      (await call(worker, 'linkedin_open', { ...setup, ...override })).error.code,
      'invalid_request',
    )
  }
  await worker.close()
})

test('LinkedIn login, listing, expanded detail and isolated cookies use only local routes', async (t) => {
  const visited = []
  const worker = createCollector({
    credentials: () => ({
      cookies: [
        { domain: '.linkedin.com', name: 'li_at', value: 'synthetic-secret' },
        { domain: 'external.invalid', name: 'irrelevant', value: 'omit' },
      ],
    }),
    route: async (route) => {
      const req = route.request()
      const u = new URL(req.url())
      assert.equal(u.origin, base)
      visited.push(u.pathname)
      assert.equal((await req.allHeaders()).cookie, 'li_at=synthetic-secret')
      let body
      if (u.pathname === '/feed/') body = '<div id="global-nav">Account</div>'
      else if (u.pathname === '/jobs/search/') {
        body = '<main><li data-occludable-job-id="123">Job</li><nav>Private Profile</nav></main>'
      } else {
        body = `<main><h1>Co-op</h1><div class="company-name">Example</div>
          <button class="jobs-description__footer-button" onclick="document.querySelector('#job-details').textContent='Expanded'">See more</button>
          <div id="job-details"></div><input value="synthetic-secret"><script>const hidden=1</script></main>`
      }
      return route.fulfill({ contentType: 'text/html', body })
    },
  })
  t.after(() => worker.close())
  const opened = await call(worker, 'linkedin_open', setup)
  assert.equal(opened.ok, true, JSON.stringify(opened.error))
  assert.equal(
    (await call(worker, 'linkedin_links', { url: 'https://other.test/jobs/search/' })).error.code,
    'identity',
  )
  const listing = await call(worker, 'linkedin_links', { url: base + '/jobs/search/' })
  assert.match(listing.data.html, /data-occludable-job-id="123"/)
  assert.doesNotMatch(listing.data.html, /Private Profile/)
  const detail = await call(worker, 'linkedin_job', { url: base + '/jobs/view/123/' })
  assert.match(detail.data.html, /Expanded/)
  assert.doesNotMatch(detail.data.html, /<script|<input|onclick/)
  assert.equal(detail.actions, 2)
  assert.equal((await call(worker, 'release')).ok, true)
  assert.deepEqual(visited, ['/feed/', '/jobs/search/', '/jobs/view/123/'])
})

test('LinkedIn rejects cross-origin form actions before credentials are entered', async (t) => {
  let visited = 0
  const worker = createCollector({
    credentials: () => ({ username: 'fixture', password: 'synthetic-secret' }),
    route: (route) => {
      visited++
      return route.fulfill({
        contentType: 'text/html',
        body: `<form action="https://other.test/">
        <input id="username"><input id="password"><button type="submit">Submit</button></form>`,
      })
    },
  })
  t.after(() => worker.close())
  const result = await call(worker, 'linkedin_open', setup)
  assert.equal(result.error.code, 'identity')
  assert.equal(visited, 1)
})
