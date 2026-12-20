/** @typedef {import('./eligibility.mjs').Job} Job */

// Keep integer metadata exact when projecting work authorization or other
// provider evidence. Only the JSON parser supplies the raw numeric token.
export function exactInteger(_key, value, context) {
  if (typeof value === 'number' && !Number.isSafeInteger(value) && /^-?\d+$/.test(context.source)) {
    return JSON.rawJSON(context.source)
  }
  return value
}

export const clean = (value) => value.trim().replace(/\s+/gu, ' ')
export const fold = (value) => clean(value).toLowerCase().replaceAll('ß', 'ss').replaceAll('ς', 'σ')
export const compare = (a, b) => (a === b ? 0 : Buffer.compare(Buffer.from(a), Buffer.from(b)))
export const scalar = (value) =>
  JSON.isRawJSON(value)
    ? value.rawJSON
    : ['string', 'number'].includes(typeof value)
      ? String(value).trim()
      : ''
export const normalized = (key) => fold(key).replace(/[^a-z0-9]/g, '')

/** Keep the first spelling of each non-empty value in evidence order. */
export function unique(values) {
  const seen = new Set()
  return values.map(clean).filter((value) => {
    const key = fold(value)
    if (!key || seen.has(key)) return false
    seen.add(key)
    return true
  })
}

/** Visit object properties in UTF-8 order, retaining provider paths through arrays. */
export function* metadata(value, path = '') {
  if (JSON.isRawJSON(value)) return
  if (Array.isArray(value)) {
    for (const [i, item] of value.entries()) yield* metadata(item, `${path}[${i}]`)
  } else if (value && typeof value === 'object') {
    for (const key of Object.keys(value).sort(compare)) {
      const next = path ? path + '.' + key : key
      yield { path: next, key: normalized(key), value: value[key] }
      yield* metadata(value[key], next)
    }
  }
}

export function scalarText(value, seasonsOnly = false) {
  const parts = []
  function visit(item) {
    if (JSON.isRawJSON(item)) parts.push(item.rawJSON)
    else if (Array.isArray(item)) item.forEach(visit)
    else if (item && typeof item === 'object') {
      for (const key of Object.keys(item).sort(compare)) {
        if (
          seasonsOnly &&
          ['description', 'content', 'qualifications', 'responsibilities'].includes(normalized(key))
        )
          continue
        visit(item[key])
      }
    } else if (scalar(item)) parts.push(scalar(item))
  }
  visit(value)
  return parts.join(' ')
}

/** @param {Job} job */
export const roleLabel = (job) => job.title + ' ' + (job.departments ?? []).join(' ')

export function matchRules(text, rules) {
  const names = []
  let points = 0
  for (const [name, pattern, weight = 0] of rules) {
    if (!pattern.test(text)) continue
    names.push(name)
    points += weight
  }
  return { names, points }
}
