/**
 * Produce the same child-company rows for the coverage artifacts and sealed
 * dashboard roster. Parent keys and exact job annotations come from Go.
 * These rows never participate in canonical source or absence counts.
 * @param {object[]} sources Finalized canonical summaries in registry order.
 * @param {object[]} mappings Ordered, validated parent mappings.
 */
export function mappedCoverage(sources, mappings) {
  const parents = new Map()
  for (const source of sources) {
    if (source.scope === 'default' || !parents.has(source.key)) parents.set(source.key, source)
  }
  return mappings.map(({ key, mapping }) => {
    const {
      child_company: company,
      parent_company: parent,
      canonical_source: platform,
      match_field,
      exact_values: accepted_values,
    } = mapping
    const source = parents.get(key)
    const counts = source?.counts
    const n = counts && Object.hasOwn(counts, company) ? counts[company] : 0
    let status = 'covered_via_parent_source'
    let error = null
    let error_type = null
    const warnings = []
    if (!source) {
      status = 'parent_source_not_configured'
      warnings.push('Canonical parent source is not present in this registry.')
    } else if (source.status === 'failed_technical') {
      status = 'parent_failed_technical'
      error = source.error
      error_type = 'inherited_parent_failure'
      warnings.push("Mapping inherited the canonical parent's technical failure.")
    } else if (!n) {
      status = 'mapped_no_current_jobs'
      warnings.push('Parent scan succeeded with zero exact mapped jobs.')
    }
    return {
      company,
      platform,
      status,
      fetched_count: source?.fetched ?? 0,
      matched_count: n,
      mapped_jobs: n,
      coverage_relationship: 'parent_company_source',
      canonical_parent: parent,
      parent_source: platform,
      parent_scan_status: source?.status ?? 'not_scanned',
      mapping_enabled: true,
      match_field,
      match_type: 'exact_normalized',
      accepted_values,
      error,
      error_type,
      remediation: null,
      warnings,
    }
  })
}
