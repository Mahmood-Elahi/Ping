import test from 'node:test'
import assert from 'node:assert/strict'
import { chromium } from 'playwright'
import { snapshot } from './linkedin-dom.mjs'

const linkedInSample = `<title>Software Intern | Example | LinkedIn</title>
<main data-job-id="1"><h1>Software Intern</h1><div class="jobs-unified-top-card__company-name">Example</div>
<div class="job-details-jobs-unified-top-card__tertiary-description-container"><span>Toronto, Canada</span><span>Hybrid</span><span>2 days ago</span></div>
<div class="jobs-description__content"><p>Develop <b>test</b> cases.</p></div>
<div class="job-details-fit-level-preferences"><strong>Internship</strong></div>
<button>Easy Apply</button>
<div class="hirer-card"><a href="/in/local/"><strong>Example Recruiter</strong></a><span class="jobs-poster__title">Recruiter</span></div>
<ul class="js-similar-jobs-list"><li><a href="/jobs/view/2/"><h3>Hardware Intern</h3></a></li></ul>
</main>`

async function fixture(t, mode) {
  const browser = await chromium.launch()
  t.after(() => browser.close())
  const page = await browser.newPage()
  await page.route('**/*', (route) => route.abort())
  return async (html) => {
    await page.setContent(html)
    return page.evaluate(snapshot, { mode, extract: true })
  }
}

test('job detail extraction keeps visible text and raw identity evidence', async (t) => {
  const read = await fixture(t, 'linkedin_job')
  const { detail } = await read(linkedInSample)
  assert.equal(detail.id, '1')
  assert.deepEqual(detail.job, {
    title: 'Software Intern',
    company: 'Example',
    location: 'Toronto, Canada',
    description: 'Develop test cases.',
    date_posted: '2 days ago',
    job_insights: 'Internship',
    company_info: 'NA',
    easy_apply: true,
    apply_info: 'Easy Apply',
    hiring_team: [{ name: 'Example Recruiter', title: 'Recruiter', href: '/in/local/' }],
    related_jobs: 'NA',
    employment_type: 'Internship',
    work_type: 'Hybrid',
  })
  assert.deepEqual(detail.related, [
    { title: 'Hardware Intern', card: { id: '', href: '/jobs/view/2/' } },
  ])
})

test('fallback selectors skip private controls and preserve public job fields', async (t) => {
  const read = await fixture(t, 'linkedin_job')
  const { detail, html } = await read(`<title> Developer | Example | LinkedIn </title>
 <main data-token="private">
 <h1>Jobs</h1>
 <form><input value="private"><button>Easy Apply</button></form>
 <nav><a href="/company/private">private</a></nav>
 <div id="job-details"> Build <b>test</b> cases.
 <template>private</template><noscript>private</noscript></div>
 <div class="jobs-company-information">Company overview</div>
 <time datetime="2026-09-01"></time>
 <ul data-test-job-skills><li>Node</li><li>node</li><li>Go</li></ul>
 <a href="https://apply.invalid/job/1">Apply</a>
 <a href="http://unsafe.invalid">Apply</a>
 <div class="hirer-card"><strong>Member</strong>
 <span class="hirer-card__connection-degree">2nd</span></div></main>`)
  assert.doesNotMatch(html, /private/)
  assert.equal(detail.job.title, 'Developer')
  assert.equal(detail.job.company, 'Example')
  assert.equal(detail.job.location, 'NA')
  assert.equal(detail.job.date_posted, '2026-09-01')
  assert.equal(detail.job.apply_info, 'https://apply.invalid/job/1')
  assert.equal(detail.job.easy_apply, false)
  assert.equal(detail.job.company_info, 'Company overview')
  assert.deepEqual(detail.job.skills, ['Node', 'Go'])
  assert.deepEqual(detail.job.hiring_team, [{ name: 'Member', connection_degree: '2nd' }])
})

test('listing extraction leaves conflicting card IDs for Go to reject', async (t) => {
  const read = await fixture(t, 'linkedin_links')
  const { listing } = await read(`<li data-occludable-job-id="123">
 <a href="/jobs/view/1">First</a></li>
 <li data-job-id="456"></li>
 <a href="/jobs/view/789/">Unrelated</a>
 <button aria-label="Next">Next</button>`)
  assert.deepEqual(listing, {
    cards: [
      { id: '123', href: '/jobs/view/1' },
      { id: '456', href: null },
    ],
    more: true,
    empty: false,
  })
  const fallback = await read('<a href="/jobs/view/1/">Role</a>')
  assert.deepEqual(fallback.listing.cards, [{ href: '/jobs/view/1/', id: '' }])
})

test('no result and pagination signals are independent of the card count', async (t) => {
  const read = await fixture(t, 'linkedin_links')
  const state = '<span class="jobs-search-pagination__page-state">1 of 3</span>'
  for (const attr of ['disabled', 'aria-disabled="true"', 'class="disabled button"']) {
    const { listing } = await read(state + `<button aria-label="Next" ${attr}></button>`)
    assert.equal(listing.more, false)
    assert.equal(listing.empty, false)
  }
  assert.equal((await read(state)).listing.more, true)
  assert.equal((await read(state.replace('1 of', '3 of'))).listing.more, false)
  assert.equal((await read('<div>No matching jobs found</div>')).listing.empty, true)
  assert.equal((await read('<div class="jobs-search-no-results"></div>')).listing.empty, true)
  assert.equal((await read('<h1>Login</h1>')).listing.empty, false)
})
