import {
  activeJobs,
  columns,
  companies,
  managed,
  newJobs,
  project,
  status,
  statusRows,
} from './views.mjs'

function gridUpdate(sheetId, gridProperties) {
  const fields = Object.keys(gridProperties)
    .sort()
    .map((name) => 'gridProperties.' + name)
  return {
    updateSheetProperties: { properties: { sheetId, gridProperties }, fields: fields.join(',') },
  }
}

/** @param {Record<string,unknown[][]>} tabs @param {Record<string,number>} ids */
export function formatting(tabs, ids) {
  const requests = []
  for (const title of managed) {
    const sheetId = ids[title]
    const n = tabs[title].length
    const cols = columns(title)
    const area = (rows, startColumnIndex, endColumnIndex) => ({
      sheetId,
      startRowIndex: 0,
      endRowIndex: rows,
      startColumnIndex,
      endColumnIndex,
    })
    const format = (range, userEnteredFormat, field) => ({
      repeatCell: { range, cell: { userEnteredFormat }, fields: 'userEnteredFormat.' + field },
    })
    const size = (dimension, index, pixelSize) => ({
      updateDimensionProperties: {
        range: { sheetId, dimension, startIndex: index, endIndex: index + 1 },
        properties: { pixelSize },
        fields: 'pixelSize',
      },
    })
    const range = area(n, 0, cols.length)
    requests.push(
      gridUpdate(sheetId, { frozenRowCount: 1 }),
      format(area(1, 0, cols.length), { textFormat: { bold: true } }, 'textFormat.bold'),
      { setBasicFilter: { filter: { range } } },
      format(range, { verticalAlignment: 'TOP' }, 'verticalAlignment'),
      size('ROWS', 0, 32),
    )
    for (const [i, [, width, wrap]] of cols.entries()) {
      requests.push(size('COLUMNS', i, width))
      if (wrap) requests.push(format(area(n, i, i + 1), { wrapStrategy: 'WRAP' }, 'wrapStrategy'))
    }
  }
  return requests
}

const validID = (id) => Number.isSafeInteger(id) && id >= 0
const validSize = (n) => Number.isSafeInteger(n) && n > 0

/** Reject ambiguous IDs and protected managed tabs before creating or resizing. */
function* prepare(tabs) {
  const metadata = yield { op: 'read sheet protections' }
  if (!Array.isArray(metadata.sheets) || !metadata.sheets.length)
    throw new Error('invalid worksheet metadata')
  const ids = Object.create(null)
  const seen = new Set()
  const resize = []
  function remember(title, id) {
    if (Object.hasOwn(ids, title) || !validID(id) || seen.has(id))
      throw new Error('invalid worksheet metadata')
    ids[title] = id
    seen.add(id)
  }
  for (const sheet of metadata.sheets) {
    const { sheetId, title, gridProperties } = sheet.properties
    if (typeof title !== 'string' || !title.trim()) throw new Error('invalid worksheet metadata')
    const name = managed.find((tab) => tab.toLowerCase() === title.trim().toLowerCase())
    if (name && name !== title) throw new Error('ambiguous worksheet metadata')
    remember(title, sheetId)
    if (!name) continue
    if (
      Object.hasOwn(sheet, 'protectedRanges') &&
      (!Array.isArray(sheet.protectedRanges) || sheet.protectedRanges.length)
    ) {
      throw new Error('managed worksheet is protected')
    }
    const { rowCount, columnCount } = gridProperties
    if (!validSize(rowCount) || !validSize(columnCount))
      throw new Error('invalid worksheet metadata')
    const grid = {}
    if (rowCount < tabs[name].length) grid.rowCount = tabs[name].length + 10
    if (columnCount < tabs[name][0].length) grid.columnCount = tabs[name][0].length
    if (Object.keys(grid).length) resize.push(gridUpdate(sheetId, grid))
  }
  const missing = managed.filter((title) => !Object.hasOwn(ids, title))
  if (missing.length) {
    const requests = missing.map((title) => ({
      addSheet: {
        properties: {
          title,
          gridProperties: {
            rowCount: Math.max(100, tabs[title].length + 10),
            columnCount: tabs[title][0].length,
          },
        },
      },
    }))
    const { replies } = yield { op: 'add sheets', input: { requests } }
    if (!Array.isArray(replies) || replies.length !== missing.length)
      throw new Error('missing worksheet confirmation')
    for (const [index, title] of missing.entries()) {
      const properties = replies[index].addSheet.properties
      if (properties.title !== title) throw new Error('worksheet title mismatch')
      remember(title, properties.sheetId)
    }
  }
  if (resize.length) yield { op: 'resize sheets', input: { requests: resize } }
  return ids
}

/** Chunk by encoded bytes. RAW prevents formula interpretation and a retry
 * of a write always uses the same absolute range.
 */
export function* writeRows(title, rows) {
  for (let start = 0; start < rows.length; ) {
    let stop = start
    let bytes = 0
    while (stop < rows.length && bytes < 1_500_000) {
      bytes += Buffer.byteLength(JSON.stringify(rows[stop])) + 1
      stop++
    }
    yield {
      op: 'write ' + title,
      input: {
        valueInputOption: 'RAW',
        data: [{ range: `'${title}'!A${start + 1}`, values: rows.slice(start, stop) }],
      },
    }
    start = stop
  }
}

/** Each yield requires a successful acknowledgement from Go's OAuth transport.
 * A failed operation terminates the exchange without final publication status.
 */
export function* publish(data) {
  const tabs = project(data)
  const ids = yield* prepare(tabs)
  for (const title of managed) {
    yield { op: 'clear ' + title, input: { ranges: [`'${title}'`] } }
    yield* writeRows(title, tabs[title])
  }
  yield { op: 'format sheets', input: { requests: formatting(tabs, ids) } }
  const final = [tabs[status][0], ...statusRows(data.latest, data.statuses, data.coverage, true)]
  yield* writeRows(status, final)
  return {
    new_jobs: tabs[newJobs].length - 1,
    active_jobs: tabs[activeJobs].length - 1,
    companies: tabs[companies].length - 1,
  }
}
