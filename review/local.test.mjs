import assert from 'node:assert/strict'
import { test } from 'node:test'
import { DatabaseSync } from 'node:sqlite'
import { mkdtempSync, rmSync } from 'node:fs'
import { join } from 'node:path'
import { tmpdir } from 'node:os'
import { openJobs } from './local.mjs'

const now = '2026-12-18T12:00:00.000000'

async function fixture(t) {
  const dir = mkdtempSync(join(tmpdir(), 'ping-desktop-'))
  const path = join(dir, 'jobs', 'jobsearch.db')
  const db = await openJobs(path)
  const reader = new DatabaseSync(path, { readOnly: true })
  t.after(() => {
    reader.close()
    db.close()
    rmSync(dir, { recursive: true })
  })
  return { db, path, reader }
}

test('the previous desktop table and metadata are readable through a second connection', async (t) => {
  const { db, reader } = await fixture(t)
  assert.equal(reader.prepare('PRAGMA journal_mode').get().journal_mode, 'wal')
  const schema = reader.prepare('PRAGMA table_info(jobs)').all()
  assert.deepEqual(
    schema.map((row) => row.name),
    [
      'id',
      'source_url',
      'source',
      'scraped_at',
      'job_title',
      'company_name',
      'job_description',
      'job_location',
      'date_posted',
      'job_insights',
      'easy_apply',
      'apply_info',
      'company_info',
      'hiring_team',
      'related_jobs',
      'created_at',
    ],
  )
  assert.deepEqual(
    schema.filter((c) => c.notnull).map((c) => c.name),
    ['job_title', 'company_name'],
  )
  const url = 'https://example.invalid/jobs/123'
  const insights =
    '{"child_brands":["Child"],"company_careers_job_id":"123","raw_metadata":{"id":999999999999999999}}'
  const row = {
    job_title: 'Software Intern',
    company_name: 'Acme',
    job_location: 'Canada',
    source: 'greenhouse:acme',
    source_url: url,
    job_insights: insights,
    apply_info: { apply_url: url },
  }
  assert.equal(await db.save(row, now), true)
  const stored = reader.prepare('SELECT * FROM jobs WHERE source_url=?').get(url)
  assert.equal(stored.scraped_at, now)
  assert.equal(stored.job_insights, insights)
  assert.equal(stored.apply_info, JSON.stringify({ apply_url: url }))
  assert.equal(stored.job_description, null)
  assert.equal(stored.easy_apply, null)
})

test('URL ownership and title fallback deduplicate across open connections', async (t) => {
  const { db, path } = await fixture(t)
  const other = await openJobs(path)
  t.after(() => other.close())
  const url = 'https://example.invalid/jobs/1'
  const role = { url, title: 'Analyst', company: 'Example' }
  assert.equal(db.exists(url), false)
  assert.equal(await db.save(role, now), true)
  assert.equal(other.exists(url), true)
  assert.equal(await other.save({ ...role, title: 'Changed' }, now), false)
  assert.equal(await db.save({ ...role, url: '' }, now), false)
  assert.equal(await db.save({ ...role, url: url + '2' }, now), true)
  assert.equal(await other.save({ ...role, url: '', company: 'Other' }, now), true)
  assert.equal(await db.save({ ...role, url: '', company: 'Other' }, now), false)
  const stats = db.stats()
  assert.equal(stats.total_jobs, 3)
  assert.deepEqual({ ...stats.top_companies[0] }, { company: 'Example', count: 2 })
  assert.deepEqual({ ...stats.by_source[0] }, { source: 'linkedin', count: 3 })
})

test('LinkedIn and legacy aliases normalize without changing detailed content', async (t) => {
  const { db, reader } = await fixture(t)
  const row = {
    position_title: 'Analyst',
    company_title: 'Other',
    work_location: 'Remote',
    job_responsibilities: ['task', 'task 2'],
    job_requirements: ['skill'],
    easy_apply: true,
    skills_required: ['SQL', 'JavaScript'],
    company_website: 'https://example.invalid',
    contact_person: 'Recruiter',
    salary_info: 'Unspecified',
    related_jobs: [{ title: 'Other role' }],
    hiring_team: [{ name: 'Member' }],
  }
  assert.equal(await db.save(row, now), true)
  const stored = reader.prepare('SELECT * FROM jobs WHERE easy_apply').get()
  assert.equal(stored.job_description, 'task\ntask 2\nRequirements:\nskill')
  assert.equal(stored.job_location, 'Remote')
  assert.equal(stored.source_url, null)
  assert.equal(stored.easy_apply, 1)
  assert.deepEqual(JSON.parse(stored.company_info), { website: row.company_website })
  assert.deepEqual(JSON.parse(stored.job_insights), row.skills_required)
  assert.deepEqual(JSON.parse(stored.hiring_team), row.hiring_team)
  assert.deepEqual(JSON.parse(stored.related_jobs), row.related_jobs)
  assert.deepEqual(JSON.parse(stored.apply_info), {
    contact_email: null,
    contact_person: 'Recruiter',
    salary_info: 'Unspecified',
  })
})

test('invalid rows fail in isolation and the next local save remains usable', async (t) => {
  const { db, reader } = await fixture(t)
  for (const row of [
    { title: 'anonymous' },
    { company: 'Acme' },
    { company: 'Acme', title: ' ' },
  ]) {
    await assert.rejects(db.save(row, now), /title and company/)
  }
  assert.equal(db.stats().total_jobs, 0)
  await db.save(
    {
      title: 'Tester',
      company: 'Acme',
      easy_apply: false,
      job_responsibilities: [],
      description: ' build ',
      requirements: 'A',
      company_info: 'NA',
      apply_info: 'External',
    },
    now,
  )
  const stored = reader.prepare('SELECT * FROM jobs').get()
  assert.equal(stored.easy_apply, 0)
  assert.equal(stored.job_description, 'build\nRequirements: A')
  assert.equal(stored.company_info, 'NA')
  assert.equal(stored.apply_info, 'External')
})
