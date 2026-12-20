/**
 * Choose indices for bounded detail hydration. Source order is authoritative
 * within a priority group. Ignore the brand fallback for roles with a signal.
 * @param {Array<{priority:number,brands?:string[]}>} rows
 * @param {number} limit
 * @returns {number[]} Positions in the original provider inventory.
 */
export function select(rows, limit) {
  if (!Number.isSafeInteger(limit) || limit < 0) throw new Error('invalid limit')
  if (rows.length <= limit) return rows.map((_, i) => i)
  const groups = Array.from({ length: 7 }, () => [])
  for (const [index, row] of rows.entries()) {
    if (!Number.isInteger(row.priority) || !groups[row.priority])
      throw new Error('invalid priority')
    groups[row.priority].push(index)
  }
  const remaining = groups.pop()
  const selected = groups.flat()
  if (selected.length >= limit) return selected.slice(0, limit)

  // One posting may cover several subsidiaries. Count all of its values
  // before considering the next posting, including on a backfill pass.
  const covered = new Set()
  function newBrand(index) {
    const before = covered.size
    for (const brand of rows[index].brands ?? []) {
      if (brand) covered.add(brand)
    }
    return covered.size !== before
  }
  selected.forEach(newBrand)
  const backfill = []
  for (const index of remaining) {
    if (newBrand(index)) {
      selected.push(index)
      if (selected.length === limit) return selected
    } else backfill.push(index)
  }
  return selected.concat(backfill.slice(0, limit - selected.length))
}
