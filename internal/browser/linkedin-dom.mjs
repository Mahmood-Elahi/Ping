/**
 * Runs in Playwright against a detached copy of the job document. Only
 * select from this copy, never the surrounding account navigation.
 * @param {{mode: string, extract: boolean}} options
 */
export function snapshot({ mode, extract }) {
  const fragment = (document.querySelector('main') || document.body).cloneNode(true)
  fragment
    .querySelectorAll('script,style,template,form,input,iframe,nav,svg,noscript')
    .forEach((el) => el.remove())
  const allowed = new Set([
    'class',
    'id',
    'href',
    'datetime',
    'disabled',
    'aria-disabled',
    'aria-label',
    'data-occludable-job-id',
    'data-job-id',
  ])
  for (const el of [fragment, ...fragment.querySelectorAll('*')]) {
    for (const name of el.getAttributeNames()) {
      if (!allowed.has(name) && !name.startsWith('data-test-')) el.removeAttribute(name)
    }
  }
  const root = document.createElement('div')
  const titleNode = document.querySelector('title')
  if (titleNode) root.append(titleNode.cloneNode(true))
  root.append(fragment)
  const html = root.innerHTML
  if (!extract) return { html }
  const clean = (value) => (value ?? '').trim().replace(/\s+/gu, ' ')
  const attr = (el, key) => el?.getAttribute(key)?.trim() ?? ''
  const text = (el, selector) => clean(el.querySelector(selector)?.textContent)
  function visible(el) {
    if (!el) return ''
    const walk = document.createTreeWalker(el, NodeFilter.SHOW_TEXT)
    const parts = []
    while (walk.nextNode()) parts.push(walk.currentNode.data)
    return clean(parts.join(' '))
  }
  function card(el) {
    const anchor = el.matches('a')
      ? el
      : el.querySelector(
          'a[href*="/jobs/view/"],a[href*="currentJobId="],a[href*="originToLandingJobPostings="]',
        )
    return {
      id: attr(el, 'data-occludable-job-id') || attr(el, 'data-job-id'),
      href: anchor ? attr(anchor, 'href') : null,
    }
  }
  if (mode === 'linkedin_links') {
    let elements = root.querySelectorAll(
      'li[data-occludable-job-id],li.jobs-search-results__list-item,li.scaffold-layout__list-item,.job-card-container,[data-job-id]',
    )
    if (!elements.length)
      elements = root.querySelectorAll(
        'a[href*="/jobs/view/"],a.job-card-container__link,a.job-card-list__title-link',
      )
    const empty =
      !!root.querySelector(
        '.jobs-search-no-results-banner,.jobs-search-no-results,.jobs-search-results-list__no-results',
      ) || /\bno (?:matching )?(?:jobs|results) (?:found|match)/i.test(visible(root))
    const next = root.querySelector(
      '.jobs-search-pagination__button--next,button[aria-label="View next page"],button[aria-label="Next"],.artdeco-pagination__button--next',
    )
    const pages = /(\d+)\s+of\s+(\d+)/i.exec(text(root, '.jobs-search-pagination__page-state'))
    const more = next
      ? !next.hasAttribute('disabled') &&
        attr(next, 'aria-disabled').toLowerCase() !== 'true' &&
        !attr(next, 'class').toLowerCase().split(/\s+/).includes('disabled')
      : !!pages && Number(pages[1]) < Number(pages[2])
    return { html, listing: { cards: Array.from(elements, card), empty, more } }
  }

  const main = root.querySelector('main') ?? root
  function read(...selectors) {
    for (const selector of selectors) {
      const value = visible(main.querySelector(selector))
      if (value) return value
    }
    return ''
  }
  function texts(selector) {
    const found = new Map()
    for (const el of main.querySelectorAll(selector)) {
      const value = visible(el)
      const key = value.toLowerCase()
      if (value && !found.has(key)) found.set(key, value)
    }
    return [...found.values()]
  }
  let title = read(
    '.jobs-unified-top-card__job-title,.job-details-jobs-unified-top-card__job-title',
    'h1[data-test-job-title],h1',
    '.job-card-container__title,.job-title',
  )
  let company = read(
    '.jobs-unified-top-card__company-name,.job-details-jobs-unified-top-card__company-name,[data-test-job-company-name]',
    '.jobs-details__top-card-company-url,.jobs-details__top-card-company-name,.company-name',
    'a[href*="/company/"]',
    '.job-card-container__company-name,.artdeco-entity-lockup__subtitle',
  )
  const parts = text(root, 'title').split('|')
  if (parts.length > 1) {
    if (!title || ['Jobs', 'LinkedIn', 'Home'].includes(title)) title = clean(parts[0])
    if (!company && parts.length > 2) company = clean(parts[1])
  }
  const location = read(
    '[data-test-job-location]',
    '.job-details-jobs-unified-top-card__tertiary-description-container span:first-child,.jobs-unified-top-card__subtitle-secondary-grouping span:first-child',
    '.jobs-unified-top-card__bullet,.job-details-jobs-unified-top-card__bullet,.job-card-container__location,.location',
    '.job-details-jobs-unified-top-card__workplace-type',
  )
  const posted = read(
    '.jobs-unified-top-card__posted-date,[data-test-job-posted-date],.posted-date',
    '.job-details-jobs-unified-top-card__tertiary-description-container span:nth-child(3)',
    '.job-card-container__posted-date,time[datetime]',
  )
  const description = read(
    '.jobs-description__content,.jobs-description-content,.jobs-box__html-content,[data-test-job-description]',
    '#job-details,.jobs-description__container,.show-more-less-html__markup',
  )
  const insights = texts(
    '.job-details-fit-level-preferences strong,.job-details-jobs-unified-top-card__job-insight,.jobs-unified-top-card__job-insight,.job-details-jobs-unified-top-card__insights li',
  )
  const info = read('.jobs-company__box,.jobs-company__content,.jobs-company-information')
  const job = {
    title,
    company,
    location: location || 'NA',
    description: description || 'NA',
    date_posted: posted || attr(main.querySelector('time'), 'datetime') || 'NA',
    job_insights: insights.join(' | ') || 'NA',
    company_info: info || 'NA',
    easy_apply: false,
    apply_info: 'NA',
    hiring_team: 'NA',
    related_jobs: 'NA',
  }
  const extra = texts(
    '.job-details-jobs-unified-top-card__tertiary-description-container span,.jobs-unified-top-card__tertiary-description-container span',
  )
  const patterns = {
    employment_type: /\b(?:full-time|part-time|contract|temporary|internship)\b/i,
    experience_level: /\b(?:entry|senior|director|executive|associate|mid)\b/i,
    work_type: /\b(?:remote|hybrid|on-site)\b/i,
    company_size: /\d+.*employees?/i,
    industry: /\bindustry|sector\b/i,
  }
  for (const part of [...insights, ...extra]) {
    for (const [key, rule] of Object.entries(patterns)) {
      if (rule.test(part)) job[key] = part
    }
  }
  for (const button of main.querySelectorAll('button,a[href],.jobs-apply-button')) {
    const label = attr(button, 'aria-label') + ' ' + visible(button)
    if (/\beasy apply\b/i.test(label)) {
      job.easy_apply = true
      job.apply_info = 'Easy Apply'
      break
    }
    if (!/\bapply\b/i.test(label)) continue
    const href = attr(button, 'href')
    try {
      const url = new URL(href)
      if (url.protocol === 'https:' && !url.port && !url.username && !url.password)
        job.apply_info = href
    } catch {
      // Non-URL buttons can still be followed by a real application link.
    }
  }
  const skills = texts(
    '.job-details-jobs-unified-top-card__job-insight-text-button,.jobs-unified-top-card__job-insight-text-button,button[aria-label*="Skills"],[data-test-job-skills] li',
  )
  if (skills.length) job.skills = skills
  const team = []
  for (const member of main.querySelectorAll(
    '.jobs-poster,.hirer-card,.job-details-people-who-can-help__section .display-flex.align-items-center',
  )) {
    const name = text(member, '.jobs-poster__name,strong')
    if (!name) continue
    const person = { name }
    const title = text(
      member,
      '.jobs-poster__title,.hirer-card__job-poster,.text-body-small.t-black',
    )
    if (title) person.title = title
    const degree = text(member, '.hirer-card__connection-degree')
    if (degree) person.connection_degree = degree
    const href = attr(member.querySelector('a[href*="/in/"]'), 'href')
    if (href) person.href = href
    team.push(person)
  }
  if (team.length) job.hiring_team = team
  const related = []
  for (const element of main.querySelectorAll(
    '.js-similar-jobs-list li,.similar-jobs .job-card,.jobs-similar-jobs .job-card-job-posting-card-wrapper',
  )) {
    const title = text(
      element,
      '.artdeco-entity-lockup__title strong,.job-card-job-posting-card-wrapper__title strong,.job-card__title,h3,h4',
    )
    if (!title) continue
    const item = { title, card: card(element) }
    for (const [key, selector] of Object.entries({
      company:
        '.artdeco-entity-lockup__subtitle,.job-card__company-name,.job-card-job-posting-card-wrapper__company',
      location: '.artdeco-entity-lockup__caption,.job-card__location',
      date: 'time,.job-card__date',
      insights: '.job-card__insight,.job-card-job-posting-card-wrapper__job-insight-text',
    })) {
      const value = text(element, selector)
      if (value) item[key] = value
    }
    related.push(item)
  }
  const id = attr(root.querySelector('.jobs-details[data-job-id],main[data-job-id]'), 'data-job-id')
  return { html, detail: { id, job, related } }
}
