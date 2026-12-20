import { pathToFileURL } from 'node:url'
import { chromium } from 'playwright'
import { CollectorError } from './errors.mjs'
import { openLinkedIn, linkedInDocument } from './linkedin.mjs'

const MAX_LINE = 1024 * 1024

const integer = (v, low, high) => Number.isSafeInteger(v) && v >= low && v <= high
const validKey = (value) => typeof value === 'string' && /^[A-Za-z0-9_-]{1,96}$/.test(value)

function approved(raw, hosts) {
  try {
    const u = new URL(raw)
    return (
      u.protocol === 'https:' &&
      !u.username &&
      !u.password &&
      !u.port &&
      hosts.includes(u.hostname) &&
      !/\/(login|signin|session|captcha|challenge)/i.test(u.pathname)
    )
  } catch {
    return false
  }
}

function validateRender(a) {
  if (
    !Array.isArray(a.hosts) ||
    !a.hosts.length ||
    a.hosts.some((h) => typeof h !== 'string' || !/^[a-z0-9.-]+$/.test(h)) ||
    !approved(a.url, a.hosts) ||
    !integer(a.timeoutMs, 1, 30000) ||
    !integer(a.maxBytes, 1, 3000000) ||
    !integer(a.scrollSteps, 0, 3) ||
    !integer(a.budget, 1, 2500) ||
    typeof a.selector !== 'string' ||
    !a.selector.trim() ||
    a.selector.length > 2048
  ) {
    throw new CollectorError('invalid_request')
  }
}

/** The optional route function supplies deterministic, network-free responses in tests. */
export function createCollector({
  launch = () => chromium.launch({ headless: true }),
  route,
  credentials,
} = {}) {
  let browser
  const contexts = new Map()

  async function open(a) {
    const key = JSON.stringify([a.hosts, a.selector])
    if (contexts.has(a.session)) {
      const existing = contexts.get(a.session)
      if (existing.key !== key) throw new CollectorError('identity')
      return existing
    }
    if (contexts.size >= 8) throw new CollectorError('limit')
    if (!browser?.isConnected()) browser = await launch()
    const context = await browser.newContext({ serviceWorkers: 'block' })
    const entry = { context, key, pages: 0, bytes: 0, dispatch: null }
    contexts.set(a.session, entry)
    await context.route('**/*', async (handler) => {
      const request = handler.request()
      const kind = request.resourceType()
      if (!entry.dispatch || ['font', 'media', 'image'].includes(kind)) return handler.abort()
      if (request.isNavigationRequest() && !approved(request.url(), a.hosts)) {
        entry.rejected = true
        return handler.abort()
      }
      if (/^https?:/.test(request.url())) entry.dispatch()
      if (route) return route(handler)
      return handler.continue()
    })
    entry.page = await context.newPage()
    return entry
  }

  async function release(session) {
    const current = contexts.get(session)
    contexts.delete(session)
    if (current?.close) await current.close()
    else if (current) await current.context.close()
  }

  async function render(a, accounting) {
    validateRender(a)
    accounting.phase = 'startup'
    const entry = await open(a)
    if (entry.pages >= 2) throw new CollectorError('limit')
    const { page } = entry
    entry.dispatch = accounting.dispatch
    const end = performance.now() + a.timeoutMs
    const remaining = () => Math.max(1, Math.floor(end - performance.now()))
    function consume() {
      if (accounting.actions >= a.budget) throw new CollectorError('limit')
      accounting.actions++
    }
    try {
      accounting.phase = 'navigation'
      consume()
      entry.pages++
      const response = await page.goto(a.url, { waitUntil: 'domcontentloaded', timeout: remaining() })
      const status = response?.status() ?? 0
      accounting.status = status
      if (entry.rejected || !approved(page.url(), a.hosts)) throw new CollectorError('identity')
      if ([401, 403, 407, 451].includes(status)) throw new CollectorError('blocked')
      if (status !== 200) throw new CollectorError('http', [408, 429, 500, 502, 503, 504].includes(status))
      accounting.phase = 'selector'
      await page.waitForSelector(a.selector, { state: 'attached', timeout: remaining() })
      accounting.phase = 'scroll'
      for (let i = 0; i < a.scrollSteps; i++) {
        if (remaining() <= 250) throw new CollectorError('timeout', true)
        consume()
        await page.mouse.wheel(0, 1600)
        await page.waitForTimeout(250)
      }
      accounting.phase = 'document'
      const html = await page.content()
      const finalURL = page.url()
      if (entry.rejected || !approved(finalURL, a.hosts)) throw new CollectorError('identity')
      entry.bytes += Buffer.byteLength(html)
      if (entry.bytes > 3000000 || Buffer.byteLength(html) > a.maxBytes) throw new CollectorError('limit')
      if (performance.now() > end) throw new CollectorError('timeout', true)
      return { html, finalURL }
    } catch (e) {
      if (entry.rejected) throw new CollectorError('identity')
      if (e instanceof CollectorError) throw e
      throw new CollectorError(
        e.name === 'TimeoutError' ? 'timeout' : 'browser',
        accounting.phase === 'navigation',
      )
    } finally {
      entry.dispatch = null
    }
  }

  /** @param {{v: number, id: string, op: string, args: object}} request */
  async function run(request, emit) {
    const { id, op, args } = request
    const accounting = {
      phase: 'input',
      actions: 0,
      requests: 0,
      status: 0,
      dispatch() {
        emit({ v: 1, id, type: 'dispatch', ordinal: ++accounting.requests })
      },
    }
    const reply = { v: 1, id, type: 'result' }
    try {
      if (!validKey(args?.session)) throw new CollectorError('invalid_request')
      if (op === 'render') reply.data = await render(args, accounting)
      else if (op === 'linkedin_open') {
        if (contexts.size) throw new CollectorError('invalid_request')
        const entry = await openLinkedIn(args, accounting, route, credentials)
        contexts.set(args.session, entry)
        reply.data = {}
      } else if (op === 'linkedin_links' || op === 'linkedin_job') {
        reply.data = await linkedInDocument(contexts.get(args.session), op, args, accounting)
      } else if (op === 'release') {
        accounting.phase = 'release'
        await release(args.session)
        reply.data = {}
      } else throw new CollectorError('invalid_request')
      reply.ok = true
    } catch (e) {
      reply.ok = false
      const error = e instanceof CollectorError ? e : new CollectorError('browser')
      reply.error = { code: error.code, retryable: error.retryable, phase: accounting.phase }
    }
    for (const k of ['actions', 'requests', 'status']) reply[k] = accounting[k]
    emit(reply)
  }

  async function close() {
    await Promise.allSettled([...contexts.keys()].map(release))
    await browser?.close()
  }
  return { run, close }
}

async function* frames(input) {
  let parts = []
  let size = 0
  for await (const chunk of input) {
    let start = 0
    while (start < chunk.length) {
      let i = chunk.indexOf(10, start)
      if (i < 0) i = chunk.length
      size += i - start
      if (size > MAX_LINE) throw new CollectorError('framing')
      parts.push(chunk.subarray(start, i))
      if (i < chunk.length) {
        let req
        try {
          req = JSON.parse(new TextDecoder('utf-8', { fatal: true }).decode(Buffer.concat(parts)))
        } catch {
          throw new CollectorError('framing')
        }
        if (req?.v !== 1 || !validKey(req.id) || !validKey(req.op)) throw new CollectorError('framing')
        yield req
        parts = []
        size = 0
      }
      start = i + 1
    }
  }
  if (size) throw new CollectorError('framing')
}

export async function serve(collector = createCollector()) {
  const stop = (code) => {
    process.exitCode = code
    process.stdin.destroy()
    void collector.close().catch(() => {})
  }
  process.once('SIGINT', () => stop(130))
  process.once('SIGTERM', () => stop(143))
  try {
    const emit = (frame) => process.stdout.write(JSON.stringify(frame) + '\n')
    for await (const request of frames(process.stdin)) {
      await collector.run(request, emit)
      if (process.exitCode) break
    }
  } catch (e) {
    if (!process.exitCode) {
      process.stderr.write('Ping browser worker stopped. Invalid input or transport failure.\n')
      process.exitCode = e.code === 'framing' ? 2 : 1
    }
  } finally {
    await collector.close()
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  serve().catch(() => {
    process.stderr.write('Ping browser worker failed.\n')
    process.exitCode = 1
  })
}
