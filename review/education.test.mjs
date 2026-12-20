import assert from 'node:assert/strict'
import test from 'node:test'
import { clauses, education } from './education.mjs'

const section = (key, ...lines) => ({ key, lines })
const classify = (...sections) => education(clauses(sections))

test('titles remain a single unit even when they contain semicolons', () => {
  const title = 'Research Intern; PhD'
  assert.deepEqual(
    [...clauses([section('title', title)])],
    [{ kind: 'title', sentence: title, text: title }],
  )
})

test('empty clauses disappear and evidence preserves the original full sentence', () => {
  const original = 'Full time;  ; PhD students only;'
  const input = [section('description', original)]
  const parts = [...clauses(input)]
  assert.deepEqual(
    parts.map((unit) => unit.text),
    ['Full time', 'PhD students only'],
  )
  const result = classify(...input)
  assert.equal(result.education_eligibility, 'graduate_only')
  assert.equal(result.education_evidence, original)
})

test('duplicate text in a structured education field can carry different evidence', () => {
  const text = 'PhD'
  const description = section('description', text)
  const field = section('education', text)
  assert.equal(classify(description).education_eligibility, 'not_stated')
  assert.equal(classify(description, field).education_reason, 'graduate_education_field')
  assert.deepEqual(
    [...clauses([description, description, field, field])].map((row) => row.kind),
    ['description', 'education'],
  )
})

test('legacy entity decoding is used for matching but excluded from display changes', () => {
  const title = 'Bachelor&#39;s degree Intern'
  const decoded = "Bachelor's degree Intern"
  const input = { ...section('title', title), decoded: { 0: { line: decoded } } }
  const result = classify(input)
  assert.equal(result.education_evidence, title)
  assert.equal(result.education_eligibility, 'undergraduate_allowed')
  const description = {
    ...section('description', 'PhD&nbsp;students only'),
    decoded: { 0: { line: 'PhD students only', parts: ['PhD students only'] } },
  }
  const duplicate = section('description', 'PhD students only')
  assert.equal([...clauses([description, duplicate])].length, 1)
})

test('an adjacent exception must be in the same field as the requirement', () => {
  const required = 'PhD students only.'
  const exception = 'Candidates from other backgrounds are welcome.'
  const same = classify(section('description', required, exception))
  assert.equal(same.education_eligibility, 'ambiguous')
  assert.equal(same.education_evidence, required + ' ' + exception)
  const across = classify(section('description', required), section('description', exception))
  assert.equal(across.education_eligibility, 'graduate_only')
  const distant = classify(section('description', required, 'Apply today.', exception))
  assert.equal(distant.education_eligibility, 'graduate_only')
})

test('separate clauses cannot combine distant degrees into inclusive eligibility', () => {
  const either = classify(section('qualification', "Bachelor's or Master's students"))
  assert.equal(either.education_reason, 'inclusive_degree_levels')
  const separate = classify(section('qualification', "Bachelor's; Master's students only"))
  assert.equal(separate.education_eligibility, 'graduate_only')
})

test('preferred graduate education stays distinct from mandatory attendance', () => {
  const preference = classify(section('qualification', 'PhD preferred'))
  assert.equal(preference.education_eligibility, 'ambiguous')
  assert.equal(preference.education_reason, 'graduate_preference_only')
  const required = classify(section('qualification', 'Currently pursuing a PhD'))
  assert.equal(required.education_reason, 'graduate_enrollment_required')
  assert.equal(required.exclusion_reason, 'graduate_only')
})

test('mixed categories inspect bounded UTF-8 context after repeated student mentions', () => {
  const prefix = 'Étudiants – students '.repeat(40)
  const result = classify(section('qualification', prefix + 'students or postdocs'))
  assert.equal(result.education_reason, 'mixed_student_graduate_categories')
  const distant = classify(section('qualification', 'Students ' + 'é'.repeat(52) + ' or postdocs'))
  assert.equal(distant.education_reason, 'graduate_program_type')
})
