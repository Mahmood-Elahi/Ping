import { readFile, stat } from 'node:fs/promises'
import { homedir } from 'node:os'
import { join } from 'node:path'
import { parseEnv } from 'node:util'
import { chromium, firefox, webkit } from 'playwright'
import { CollectorError } from './errors.mjs'

const browsers = { chromium, firefox, webkit }
const root = 'https://www.linkedin.com'
const signedIn = '#global-nav,.nav-main,.search-global-typeahead,.feed-identity-module'
const cards =
  'li[data-occludable-job-id],.jobs-search-results__list-item,.job-card-container,[data-job-id],a[href*="/jobs/view/"]'
const noMatches =
  '.jobs-search-no-results-banner,.jobs-search-no-results,.jobs-search-results-list__no-results'
const expandHome = (path) => (path.startsWith('~/') ? join(homedir(), path.slice(2)) : path)

async function smallFile(path) {
  const info = await stat(expandHome(path))
  if (!info.isFile() || info.size > 1024 * 1024) throw new CollectorError('invalid_request')
  return readFile(expandHome(path), 'utf8')
}

// Only the dedicated LinkedIn worker reads this account configuration.
export async function account() {
  if (process.env.PING_LINKEDIN !== '1') throw new CollectorError('invalid_request')
  let local = {}
  try {
    local = parseEnv(await smallFile('.env'))
  } catch (error) {
    if (error.code !== 'ENOENT') throw error
  }
  const get = (key) => process.env[key] ?? local[key] ?? ''
  const file = get('LINKEDIN_COOKIES_FILE')
  const liAt = get('LINKEDIN_LI_AT')
  const profile = get('LINKEDIN_CHROME_PROFILE_DIR')
  const username = get('LINKEDIN_USERNAME')
  const password = get('LINKEDIN_PASSWORD')
  if (file) {
    const data = JSON.parse(await smallFile(file))
    const cookies = Array.isArray(data) ? data : data.cookies
    if (!Array.isArray(cookies)) throw new CollectorError('invalid_request')
    return { profile, cookies }
  }
  if (liAt) return { profile, cookies: [{ name: 'li_at', value: liAt, domain: '.linkedin.com' }] }
  if (profile) return { profile }
  if (!username || !password) throw new CollectorError('invalid_request')
  return { username, password }
}

function cookieBundle(entries) {
  const result = []
  for (const entry of entries) {
    const domain = entry.domain || '.linkedin.com'
    if (!/^\.?(?:[a-z0-9-]+\.)*linkedin\.com$/i.test(domain)) continue
    if (!entry.name || typeof entry.value !== 'string') throw new CollectorError('invalid_request')
    const cookie = {
      name: entry.name,
      value: entry.value,
      domain,
      path: entry.path || '/',
      secure: true,
      httpOnly: entry.httpOnly ?? true,
    }
    const expires = entry.expirationDate ?? entry.expires
    if (Number.isFinite(expires) && expires > 0) cookie.expires = expires
    const sameSite = { lax: 'Lax', strict: 'Strict', none: 'None', no_restriction: 'None' }[
      entry.sameSite?.toLowerCase()
    ]
    if (sameSite) cookie.sameSite = sameSite
    result.push(cookie)
  }
  if (!result.length) throw new CollectorError('invalid_request')
  return result
}

function parseProxy(value) {
  if (!value) return undefined
  const u = new URL(value.includes('://') ? value : 'http://' + value)
  if (!['http:', 'https:', 'socks5:'].includes(u.protocol) || !u.host || u.search || u.hash) {
    throw new CollectorError('invalid_request')
  }
  const proxy = { server: u.protocol + '//' + u.host }
  if (u.username) proxy.username = decodeURIComponent(u.username)
  if (u.password) proxy.password = decodeURIComponent(u.password)
  return proxy
}

function checkAddress(raw, mode) {
  let u
  try {
    u = new URL(raw)
  } catch {
    throw new CollectorError('identity')
  }
  if (u.username || u.password || ![root, 'https://linkedin.com'].includes(u.origin))
    throw new CollectorError('identity')
  if (/^\/(checkpoint|challenge|authwall|captcha)/i.test(u.pathname)) throw new CollectorError('blocked')
  if (mode === 'linkedin_links' && !/^\/jobs\/search\/?$/.test(u.pathname))
    throw new CollectorError('identity')
  if (mode === 'linkedin_job' && !/^\/jobs\/view\/(?:[^/]+-)?\d{1,24}\/?$/.test(u.pathname))
    throw new CollectorError('identity')
  return u
}

/** Open a dedicated authenticated session. Login challenges are terminal. */
export async function openLinkedIn(args, accounting, route, credentials = account) {
  const { browser, headless, timeoutMs, proxy } = args
  if (
    !Object.hasOwn(browsers, browser) ||
    typeof headless !== 'boolean' ||
    typeof args.private !== 'boolean' ||
    typeof proxy !== 'string' ||
    !Number.isInteger(timeoutMs) ||
    timeoutMs < 1000 ||
    timeoutMs > 300000
  ) {
    throw new CollectorError('invalid_request')
  }
  accounting.phase = 'startup'
  const auth = await credentials()
  if (auth.profile && browser !== 'chromium') throw new CollectorError('invalid_request')
  const env = Object.fromEntries(Object.entries(process.env).filter(([key]) => !key.startsWith('LINKEDIN_')))
  const options = { headless, proxy: parseProxy(proxy), env }
  const config = { serviceWorkers: 'block', acceptDownloads: false }
  const engine = browsers[browser]
  let instance
  let context
  const close = async () => {
    try {
      await context?.close()
    } finally {
      await instance?.close()
    }
  }
  const entry = { close, accounting, mode: 'linkedin_open' }
  try {
    if (auth.profile) {
      context = await engine.launchPersistentContext(expandHome(auth.profile), { ...options, ...config })
    } else {
      instance = await engine.launch(options)
      context = await instance.newContext(config)
    }
    context.setDefaultTimeout(timeoutMs)
    await context.route('**/*', async (handler) => {
      const req = handler.request()
      const current = entry.accounting
      if (!current || ['media', 'image', 'font'].includes(req.resourceType())) return handler.abort()
      if (req.isNavigationRequest()) {
        try {
          checkAddress(req.url())
        } catch {
          if (req.frame() === entry.page?.mainFrame()) entry.blocked = true
          return handler.abort()
        }
      }
      const u = new URL(req.url())
      if (u.protocol !== 'https:' || (args.private && !/(?:^|\.)(linkedin|licdn)\.com$/.test(u.hostname)))
        return handler.abort()
      current.dispatch()
      return route ? route(handler) : handler.continue()
    })
    if (auth.cookies) await context.addCookies(cookieBundle(auth.cookies))
    const page = (entry.page = await context.newPage())
    accounting.phase = 'authentication'
    accounting.actions++
    const form = !auth.profile && !auth.cookies
    const res = await page.goto(root + (form ? '/login' : '/feed/'), { waitUntil: 'domcontentloaded' })
    accounting.status = res?.status() ?? 0
    if (entry.blocked || accounting.status !== 200) throw new CollectorError('blocked')
    if (form) {
      const u = checkAddress(page.url())
      if (u.origin !== root || !u.pathname.startsWith('/login')) throw new CollectorError('blocked')
      const action = await page.locator('#password').evaluate((el) => el.form?.action)
      if (!action || checkAddress(action).origin !== root) throw new CollectorError('identity')
      await page.locator('#username').fill(auth.username)
      await page.locator('#password').fill(auth.password)
      accounting.actions++
      await page.locator('button[type="submit"]').first().click()
    }
    await page.locator(signedIn).first().waitFor({ state: 'attached' })
    const final = checkAddress(page.url())
    if (entry.blocked || final.pathname.startsWith('/login')) throw new CollectorError('blocked')
    entry.accounting = null
    return entry
  } catch (err) {
    await close().catch(() => {})
    if (err instanceof CollectorError) throw err
    throw new CollectorError(accounting.phase === 'authentication' ? 'blocked' : 'browser')
  }
}

async function scrollCards(page, accounting) {
  const list = page
    .locator(
      '.scaffold-layout__list,.jobs-search-results-list,.jobs-search-results__list-container,.jobs-search__results-list',
    )
    .first()
  if (!(await list.count())) return
  let previous = ''
  for (let i = 0; i < 20; i++) {
    const position = await list.evaluate((el) => {
      el.scrollTop += Math.max(el.clientHeight, 500)
      return [el.scrollTop, el.scrollHeight, el.childElementCount].join(',')
    })
    accounting.actions++
    if (position === previous) break
    previous = position
    await page.waitForTimeout(250)
  }
}

/** The worker returns a bounded job DOM. Go owns parsing, identity and pagination. */
export async function linkedInDocument(entry, mode, args, accounting) {
  if (!entry || entry.mode !== 'linkedin_open' || entry.blocked) throw new CollectorError('blocked')
  checkAddress(args.url, mode)
  entry.accounting = accounting
  const { page } = entry
  try {
    accounting.phase = 'navigation'
    accounting.actions++
    const res = await page.goto(args.url, { waitUntil: 'domcontentloaded' })
    accounting.status = res?.status() ?? 0
    if (entry.blocked || [401, 403, 407, 429].includes(accounting.status)) throw new CollectorError('blocked')
    if (accounting.status !== 200) throw new CollectorError('http')
    checkAddress(page.url(), mode)
    accounting.phase = 'selector'
    if (mode === 'linkedin_links') {
      await page
        .locator(cards + ',' + noMatches)
        .first()
        .waitFor({ state: 'attached' })
      accounting.phase = 'scroll'
      await scrollCards(page, accounting)
    } else {
      await page
        .locator('h1,.jobs-unified-top-card__job-title,.job-details-jobs-unified-top-card__job-title')
        .first()
        .waitFor({ state: 'attached' })
      const expand = page
        .locator('.jobs-description__footer-button,button[aria-label*="see more description" i]')
        .first()
      if (await expand.isVisible()) {
        accounting.actions++
        await expand.click()
      }
    }
    accounting.phase = 'document'
    checkAddress(page.url(), mode)
    if (entry.blocked) throw new CollectorError('blocked')
    const html = await page.evaluate(() => {
      const fragment = (document.querySelector('main') || document.body).cloneNode(true)
      fragment
        .querySelectorAll('script,style,template,form,input,iframe,nav,svg,noscript')
        .forEach((el) => el.remove())
      for (const el of fragment.querySelectorAll('*')) {
        for (const name of el.getAttributeNames()) {
          if (
            ![
              'class',
              'id',
              'href',
              'datetime',
              'disabled',
              'aria-disabled',
              'aria-label',
              'data-occludable-job-id',
              'data-job-id',
            ].includes(name) &&
            !name.startsWith('data-test-')
          )
            el.removeAttribute(name)
        }
      }
      return (document.querySelector('title')?.outerHTML ?? '') + fragment.outerHTML
    })
    if (Buffer.byteLength(html) > 3000000) throw new CollectorError('limit')
    return { html, finalURL: page.url() }
  } catch (e) {
    if (entry.blocked) throw new CollectorError('blocked')
    if (e instanceof CollectorError) throw e
    throw new CollectorError(e.name === 'TimeoutError' ? 'timeout' : 'browser')
  } finally {
    entry.accounting = null
  }
}
