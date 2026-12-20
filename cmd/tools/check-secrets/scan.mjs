// Offline credential shape check. Never print matching content or Git diagnostics.
import { spawn } from 'node:child_process'
import { lstat, readFile } from 'node:fs/promises'
import { once } from 'node:events'
import { createInterface } from 'node:readline'

const limit = 8 * 1024 * 1024
const patterns = {
  google_api_key: /AIza[0-9A-Za-z_-]{20,}/g,
  private_key: /-----BEGIN (RSA |EC |OPENSSH )?PRIVATE KEY-----/g,
  github_token: /(ghp_|github_pat_)[0-9A-Za-z_]{20,}/g,
  aws_access_key: /AKIA[0-9A-Z]{16}/g,
  slack_token: /xox[baprs]-[0-9A-Za-z-]{20,}/g,
  openai_key: /sk-(proj-)?[0-9A-Za-z_-]{20,}/g,
  tavily_key: /tvly-[0-9A-Za-z_-]{20,}/g,
  oauth_access_token: /ya29\.[0-9A-Za-z_-]{20,}/g,
  jwt: /eyJ[0-9A-Za-z_-]{10,}\.[0-9A-Za-z_-]{10,}\.[0-9A-Za-z_-]{10,}/g,
  credentialed_url: /https?:\/\/[^\s/:@]{1,128}:[^\s/@]{8,256}@[^\s/]+/gu,
}

/**
 * @param {string} path Relative filename, prefixed with history: for blobs.
 * @param {Buffer} data
 * @returns {string[]} Path and count only, safe to print in an Actions log.
 */
export function findings(path, data) {
  if (data.length > limit || data.subarray(0, 4096).includes(0)) return []
  const value = data.toString('utf8')
  const label = JSON.stringify(path.replaceAll('::', '_').replaceAll('##[', '_'))
  const results = []
  for (const [name, pattern] of Object.entries(patterns)) {
    if (
      name === 'private_key' &&
      path === 'history:tests/test_google_sheets_publisher.py' &&
      value.includes('PRIVATEKEYMATERIALSHOULDNEVERAPPEAR')
    )
      continue
    const n = value.match(pattern)?.length
    if (n) results.push(`finding ${label} ${name}=${n}`)
  }
  return results
}

// Connect only local Git pipes. Disable lazy fetching for partial clones.
async function git(args, consume, input) {
  const child = spawn('git', args, {
    env: { ...process.env, GIT_NO_LAZY_FETCH: '1' },
    stdio: [input ? 'pipe' : 'ignore', 'pipe', 'ignore'],
  })
  const exit = once(child, 'close')
  try {
    const reading = consume(child.stdout)
    if (input) {
      child.stdin.on('error', () => child.kill())
      child.stdin.end(input)
    }
    const [result, [code]] = await Promise.all([reading, exit])
    if (code !== 0) throw new Error('git failed')
    return result
  } finally {
    if (child.exitCode === null) child.kill()
  }
}

async function* paths(stream) {
  stream.setEncoding('utf8')
  let pending = ''
  for await (const chunk of stream) {
    const files = (pending + chunk).split('\0')
    pending = files.pop()
    yield* files
  }
  if (pending) throw new Error('incomplete file listing')
}

/** Read Git's byte-counted batch stream without decoding binary blobs, commits
 * or oversized data. A short or surplus response invalidates the scan.
 * @param {AsyncIterable<Buffer>} stream
 * @param {Map<string,string>} objects
 */
export async function* blobs(stream, objects) {
  const ids = objects.keys()
  let header = ''
  let remaining = 0
  let data
  let path
  let offset = 0
  for await (const chunk of stream) {
    let start = 0
    while (start < chunk.length) {
      if (!remaining) {
        const end = chunk.indexOf(10, start)
        header += chunk.toString('ascii', start, end === -1 ? chunk.length : end)
        if (header.length > 128) throw new Error('invalid git object header')
        if (end === -1) break
        const match = /^([a-f0-9]+) (blob|tree|tag|commit) (\d+)$/.exec(header)
        if (!match || match[1] !== ids.next().value) throw new Error('unexpected git object')
        const size = Number(match[3])
        if (!Number.isSafeInteger(size + 1)) throw new Error('invalid git object size')
        path = objects.get(match[1])
        data = match[2] === 'blob' && size <= limit ? Buffer.allocUnsafe(size) : undefined
        start = end + 1
        remaining = size + 1
        offset = 0
        header = ''
      } else {
        const bytes = Math.min(remaining, chunk.length - start)
        if (data) chunk.copy(data, offset, start, start + Math.min(bytes, remaining - 1))
        offset += bytes
        remaining -= bytes
        start += bytes
        if (remaining === 0) {
          if (chunk[start - 1] !== 10) throw new Error('missing git object separator')
          if (data) yield { path, data }
        }
      }
    }
  }
  if (remaining || header || !ids.next().done) throw new Error('truncated git object stream')
}

async function history(inspect) {
  const objects = await git(['rev-list', '--objects', '--all'], async (stream) => {
    const objects = new Map()
    for await (const line of createInterface({ input: stream, crlfDelay: Infinity })) {
      const [id, ...parts] = line.split(' ')
      if (!/^(?:[a-f0-9]{40}|[a-f0-9]{64})$/.test(id)) throw new Error('invalid git object ID')
      objects.set(id, parts.join(' '))
    }
    return objects
  })
  if (!objects.size) return
  const ids = [...objects.keys()].join('\n') + '\n'
  await git(
    ['cat-file', '--batch'],
    async (stream) => {
      for await (const { path, data } of blobs(stream, objects)) inspect('history:' + path, data)
    },
    ids,
  )
}

/** Check tracked files and, by default, untracked non-ignored files. */
export async function scan({ tracked = false, all = false }, print) {
  let found = false
  function inspect(path, data) {
    for (const line of findings(path, data)) {
      found = true
      print(line)
    }
  }
  await git(['ls-files', tracked ? '-c' : '-co', '--exclude-standard', '-z'], async (stream) => {
    for await (const path of paths(stream)) {
      let info
      try {
        info = await lstat(path)
      } catch (error) {
        if (error.code === 'ENOENT') continue
        throw error
      }
      if (info.isFile() && info.size <= limit) inspect(path, await readFile(path))
    }
  })
  if (all && !found) await history(inspect)
  if (!found) print('public-release secret scan passed')
  return found ? 1 : 0
}

if (import.meta.main) {
  try {
    const flags = process.argv.slice(2)
    if (flags.some((flag) => !['--tracked', '--history'].includes(flag)))
      throw new Error('invalid argument')
    process.exitCode = await scan(
      { tracked: flags.includes('--tracked'), all: flags.includes('--history') },
      console.log,
    )
  } catch {
    console.error('secret scan could not finish')
    process.exitCode = 2
  }
}
