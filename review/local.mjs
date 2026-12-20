import { mkdirSync } from 'node:fs'
import { dirname } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { scalar } from './text.mjs'

// Existing desktop schema, shared by search and student commands.
const schema = `CREATE TABLE IF NOT EXISTS jobs (
        id INTEGER PRIMARY KEY AUTOINCREMENT, source_url TEXT, source TEXT, scraped_at TEXT,
        job_title TEXT NOT NULL, company_name TEXT NOT NULL, job_description TEXT, job_location TEXT,
        date_posted TEXT, job_insights TEXT, easy_apply BOOLEAN, apply_info TEXT, company_info TEXT,
        hiring_team TEXT, related_jobs TEXT, created_at TEXT DEFAULT CURRENT_TIMESTAMP,
        UNIQUE(source_url, job_title, company_name))`

// Keep the duplicate check and insert in one statement. A URL takes
// precedence over title/company even if the employer has renamed the role.
const insert = `INSERT OR IGNORE INTO jobs(
        source_url,source,scraped_at,job_title,company_name,job_description,job_location,date_posted,
        job_insights,easy_apply,apply_info,company_info,hiring_team,related_jobs)
        SELECT ?,?,?,?,?,?,?,?,?,?,?,?,?,? WHERE NOT EXISTS (SELECT 1 FROM jobs WHERE
        (?1 IS NOT NULL AND source_url=?1) OR (?1 IS NULL AND job_title=?4 AND company_name=?5))`

function value(row, keys, fallback = null) {
  for (const key of keys) {
    const v = row[key]
    if (v == null || v === '' || v === false) continue
    if (typeof v === 'object' && !Object.keys(v).length) continue
    return v
  }
  return fallback
}

function strings(value) {
  if (Array.isArray(value)) return value.map(scalar).filter(Boolean)
  if (typeof value === 'string' && value.trim()) return [value.trim()]
  return []
}

function json(value) {
  if (value == null || typeof value === 'string') return value ?? null
  return JSON.stringify(value)
}

/** Map both LinkedIn and employer review rows to the existing desktop columns. */
function values(row, now) {
  const field = (...keys) => keys.map((key) => scalar(row[key])).find(Boolean) ?? null
  const title = field('job_title', 'title', 'position_title')
  const company = field('company_name', 'company', 'company_title')
  if (!title || !company) throw new Error('job title and company are required')
  const description = strings(
    value(row, ['job_responsibilities', 'job_description', 'about_job', 'description']),
  )
  const requirements = value(row, ['job_requirements', 'requirements'])
  if (typeof requirements === 'string') description.push('Requirements: ' + requirements)
  if (Array.isArray(requirements)) description.push('Requirements:', ...strings(requirements))
  const apply = {
    contact_email: row.contact_email_or_linkedin ?? null,
    contact_person: row.contact_person ?? null,
    salary_info: row.salary_info ?? null,
  }
  const info = { website: row.company_website ?? null }
  return [
    field('source_url', 'url', 'job_url', 'link'),
    field('source') ?? 'linkedin',
    field('scraped_at') ?? now,
    title,
    company,
    description.join('\n') || null,
    field('job_location', 'location', 'work_location'),
    field('date_posted', 'posted_date', 'posting_date', 'date'),
    json(value(row, ['job_insights', 'skills_required'])),
    typeof row.easy_apply === 'boolean' ? Number(row.easy_apply) : (row.easy_apply ?? null),
    json(value(row, ['apply_info'], apply)),
    json(value(row, ['company_info', 'about_company'], info)),
    json(row.hiring_team),
    json(row.related_jobs),
  ]
}

/**
 * One connection per command, closed on worker EOF. The built-in driver
 * is loaded only for local search, never during a dashboard publication.
 */
export async function openJobs(path) {
  const { DatabaseSync } = await import('node:sqlite')
  mkdirSync(dirname(path), { recursive: true, mode: 0o700 })
  const db = new DatabaseSync(path)
  try {
    db.exec('PRAGMA busy_timeout=5000')
    db.exec('PRAGMA journal_mode=WAL')
    db.exec(schema)
    const exists = db.prepare('SELECT EXISTS(SELECT 1 FROM jobs WHERE source_url=?) AS found')
    const save = db.prepare(insert)
    return {
      close: () => db.close(),
      exists(url) {
        return Boolean(exists.get(url).found)
      },
      async save(row, now) {
        const params = values(row, now)
        for (let attempt = 1; ; attempt++) {
          try {
            return save.run(...params).changes === 1
          } catch (error) {
            if (attempt === 3) throw error
            await delay(500 * attempt)
          }
        }
      },
      stats() {
        return {
          total_jobs: db.prepare('SELECT count(*) AS n FROM jobs').get().n,
          top_companies: db
            .prepare(
              `SELECT coalesce(company_name,'') AS company,count(*) AS count FROM jobs GROUP BY company_name ORDER BY count(*) DESC LIMIT 10`,
            )
            .all(),
          by_source: db
            .prepare(
              `SELECT coalesce(source,'') AS source,count(*) AS count FROM jobs GROUP BY source`,
            )
            .all(),
        }
      },
    }
  } catch (error) {
    db.close()
    throw error
  }
}
