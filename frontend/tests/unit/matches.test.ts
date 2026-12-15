import { describe, expect, it } from 'vitest'
import type { Match, MatchSuggestion } from '../../app/types'
import {
  candidateAttributeLabels,
  createAttributeFields,
  createPendingTracker,
  decisionInput,
  decisionTargetLabel,
  mergeRowFormValues,
  missingCandidateAttributes,
  missingRequired,
  normalizeAttribute,
  normalizeMatchStage,
  pendingFirst,
  prefilledCreateAttributes,
  requiredCreateAttributes,
  rowPatch,
  splitCandidateName,
  suggestionLabel,
} from '../../app/utils/matches'

/**
 * Review 2's pure helpers: the decision payload the PUT sends, the create
 * attribute form's field list and validation, the missing-required check
 * and the row PATCH body.
 *
 * Money and percent stay strings: `normalizeAttribute` reuses
 * `normalizeDecimalInput` and compares the normalized text, it never parses
 * a float.
 */

function m(id: string, overrides: Partial<Match> = {}): Match {
  return {
    id,
    entity: 'client',
    source_key: 'acme',
    source_display: 'ACME spa',
    variants: ['ACME spa'],
    row_count: 1,
    suggestions: [],
    decision: 'pending',
    matched_id: null,
    merged_into: null,
    attributes: {},
    decided_at: null,
    ...overrides,
  }
}

function field(entity: Parameters<typeof createAttributeFields>[0], key: string) {
  const found = createAttributeFields(entity).find(item => item.key === key)
  if (!found) throw new Error(`no field ${key} for ${entity}`)
  return found
}

describe('decisionInput', () => {
  it('link', () => {
    expect(decisionInput(m('M1'), { kind: 'link', matchedId: 'E1' }))
      .toEqual({ match_id: 'M1', decision: 'link', matched_id: 'E1' })
  })

  it('create carries attributes, never matched_id', () => {
    expect(decisionInput(m('M1', { matched_id: 'X' }), { kind: 'create', attributes: { fee_percentage: '15.00' } }))
      .toEqual({ match_id: 'M1', decision: 'create', attributes: { fee_percentage: '15.00' } })
  })

  it('merge', () => {
    expect(decisionInput(m('M1'), { kind: 'merge', mergedInto: 'M2' }))
      .toEqual({ match_id: 'M1', decision: 'merge', merged_into: 'M2' })
  })

  it('re-deciding an already created entity needs confirm flag', () => {
    expect(decisionInput(m('M1', { decision: 'create', matched_id: 'E9' }), { kind: 'link', matchedId: 'E1' }, true))
      .toEqual({ match_id: 'M1', decision: 'link', matched_id: 'E1', confirm_leave_created: true })
  })

  it('required attributes', () => {
    expect(requiredCreateAttributes('candidate')).toEqual(['first_name', 'last_name', 'main_role'])
  })

  it('create without attributes carries no attributes key', () => {
    expect(decisionInput(m('M1'), { kind: 'create' })).toEqual({ match_id: 'M1', decision: 'create' })
  })

  it('omits the confirm flag unless it is true', () => {
    expect(decisionInput(m('M1'), { kind: 'merge', mergedInto: 'M2' }, false))
      .toEqual({ match_id: 'M1', decision: 'merge', merged_into: 'M2' })
  })
})

describe('requiredCreateAttributes', () => {
  it('client needs a fee percentage', () => {
    expect(requiredCreateAttributes('client')).toEqual(['fee_percentage'])
  })

  it('candidates need both names and a role', () => {
    expect(requiredCreateAttributes('candidate')).toEqual(['first_name', 'last_name', 'main_role'])
  })

  it('account managers need nothing', () => {
    expect(requiredCreateAttributes('account_manager')).toEqual([])
  })
})

describe('createAttributeFields', () => {
  it('describes the client attributes with the fee required', () => {
    expect(createAttributeFields('client')).toEqual([
      { key: 'name', label: 'Name', input: 'text', required: false },
      { key: 'fee_percentage', label: 'Fee %', input: 'percent', required: true },
      { key: 'courtesy_emails', label: 'Courtesy emails', input: 'tags', required: false },
      { key: 'requires_po', label: 'Requires PO', input: 'switch', required: false },
    ])
  })

  it('describes the candidate attributes with both names and the role required', () => {
    expect(createAttributeFields('candidate')).toEqual([
      { key: 'first_name', label: 'First name', input: 'text', required: true },
      { key: 'last_name', label: 'Last name', input: 'text', required: true },
      { key: 'birth_date', label: 'Birth date', input: 'date', required: false },
      { key: 'nationality', label: 'Nationality', input: 'text', required: false },
      { key: 'main_role', label: 'Main role', input: 'text', required: true },
    ])
  })

  it('describes the account manager attributes', () => {
    expect(createAttributeFields('account_manager')).toEqual([
      { key: 'name', label: 'Name', input: 'text', required: false },
      { key: 'email', label: 'Email', input: 'email', required: false },
    ])
  })
})

describe('missingRequired', () => {
  it('names every required key that is absent or blank', () => {
    expect(missingRequired('candidate', { first_name: 'Mario', last_name: '  ', main_role: 'Dev' })).toEqual(['last_name'])
    expect(missingRequired('candidate', {})).toEqual(['first_name', 'last_name', 'main_role'])
  })

  it('accepts a client with a fee and needs nothing else', () => {
    expect(missingRequired('client', { fee_percentage: '15.00' })).toEqual([])
    expect(missingRequired('client', { fee_percentage: '' })).toEqual(['fee_percentage'])
  })

  it('account managers have no required attribute', () => {
    expect(missingRequired('account_manager', {})).toEqual([])
  })
})

describe('missingCandidateAttributes', () => {
  it('flags a candidate create lacking any of the three, in stable order', () => {
    expect(missingCandidateAttributes(m('M1', { entity: 'candidate', decision: 'create', attributes: {} })))
      .toEqual(['first_name', 'last_name', 'main_role'])
    expect(missingCandidateAttributes(m('M1', {
      entity: 'candidate',
      decision: 'create',
      attributes: { first_name: 'Mario', last_name: 'Rossi' },
    }))).toEqual(['main_role'])
    expect(missingCandidateAttributes(m('M1', {
      entity: 'candidate',
      decision: 'create',
      attributes: { main_role: 'Dev' },
    }))).toEqual(['first_name', 'last_name'])
  })

  it('treats blank values as missing and complete ones as clean', () => {
    expect(missingCandidateAttributes(m('M1', {
      entity: 'candidate',
      decision: 'create',
      attributes: { first_name: 'Mario', last_name: 'Rossi', main_role: '  ' },
    }))).toEqual(['main_role'])
    expect(missingCandidateAttributes(m('M1', {
      entity: 'candidate',
      decision: 'create',
      attributes: { first_name: 'Mario', last_name: 'Rossi', main_role: 'Dev' },
    }))).toEqual([])
  })

  it('ignores non-create decisions and other entities', () => {
    expect(missingCandidateAttributes(m('M1', { entity: 'candidate', decision: 'pending', attributes: {} }))).toEqual([])
    expect(missingCandidateAttributes(m('M1', { entity: 'candidate', decision: 'link', attributes: {} }))).toEqual([])
    expect(missingCandidateAttributes(m('M1', { entity: 'candidate', decision: 'merge', attributes: {} }))).toEqual([])
    expect(missingCandidateAttributes(m('M1', { entity: 'client', decision: 'create', attributes: {} }))).toEqual([])
  })

  it('formats the missing attribute labels for the badge and the alert', () => {
    expect(candidateAttributeLabels(['main_role'])).toEqual(['main role'])
    expect(candidateAttributeLabels(['first_name', 'main_role'])).toEqual(['first name', 'main role'])
    expect(candidateAttributeLabels(['first_name', 'last_name', 'main_role'])).toEqual(['first name', 'last name', 'main role'])
  })
})

describe('splitCandidateName', () => {
  it('splits a two-word name', () => {
    expect(splitCandidateName('Alberto Marchetti')).toEqual({ first_name: 'Alberto', last_name: 'Marchetti' })
  })

  it('keeps particles with the surname', () => {
    expect(splitCandidateName('Marco De Luca')).toEqual({ first_name: 'Marco', last_name: 'De Luca' })
    expect(splitCandidateName('Anna Della Rovere')).toEqual({ first_name: 'Anna', last_name: 'Della Rovere' })
    expect(splitCandidateName('Luca Di Maio')).toEqual({ first_name: 'Luca', last_name: 'Di Maio' })
    expect(splitCandidateName('Maria van Beethoven')).toEqual({ first_name: 'Maria', last_name: 'van Beethoven' })
    expect(splitCandidateName('Maria Rita Dal Ponte')).toEqual({ first_name: 'Maria Rita', last_name: 'Dal Ponte' })
  })

  it('puts a one-word name in first_name', () => {
    expect(splitCandidateName('Cher')).toEqual({ first_name: 'Cher', last_name: '' })
  })

  it('returns empty values for an empty or blank display', () => {
    expect(splitCandidateName('')).toEqual({ first_name: '', last_name: '' })
    expect(splitCandidateName('   ')).toEqual({ first_name: '', last_name: '' })
  })
})

describe('prefilledCreateAttributes', () => {
  it('fills missing candidate names from source_display and never prefills role', () => {
    const match = m('M1', {
      entity: 'candidate',
      source_display: 'Alberto Marchetti',
      attributes: {},
    })
    expect(prefilledCreateAttributes(match)).toEqual({ first_name: 'Alberto', last_name: 'Marchetti' })
    expect('main_role' in prefilledCreateAttributes(match)).toBe(false)
  })

  it('keeps attributes already present on the match', () => {
    const match = m('M1', {
      entity: 'candidate',
      source_display: 'Alberto Marchetti',
      attributes: { first_name: 'Bob', last_name: 'Smith', main_role: 'Dev', nationality: 'IT' },
    })
    expect(prefilledCreateAttributes(match)).toEqual({
      first_name: 'Bob',
      last_name: 'Smith',
      main_role: 'Dev',
      nationality: 'IT',
    })
  })

  it('fills only the missing name and leaves the other attributes alive', () => {
    const match = m('M1', {
      entity: 'candidate',
      source_display: 'Marco De Luca',
      attributes: { first_name: 'Mario', main_role: 'Dev' },
    })
    expect(prefilledCreateAttributes(match)).toEqual({
      first_name: 'Mario',
      last_name: 'De Luca',
      main_role: 'Dev',
    })
  })

  it('leaves other entities untouched', () => {
    const match = m('M1', { entity: 'client', source_display: 'Acme spa', attributes: { name: 'Acme' } })
    expect(prefilledCreateAttributes(match)).toEqual({ name: 'Acme' })
  })

  it('does not mutate the match attributes', () => {
    const attributes = {}
    const match = m('M1', {
      entity: 'candidate',
      source_display: 'Cher',
      attributes,
    })
    expect(prefilledCreateAttributes(match)).toEqual({ first_name: 'Cher' })
    expect(attributes).toEqual({})
  })
})

describe('normalizeAttribute', () => {
  it('normalizes a percent typed like money', () => {
    expect(normalizeAttribute(field('client', 'fee_percentage'), '15,5')).toEqual({ value: '15.50' })
  })

  it('accepts the 0 and 100 boundaries', () => {
    expect(normalizeAttribute(field('client', 'fee_percentage'), '0')).toEqual({ value: '0.00' })
    expect(normalizeAttribute(field('client', 'fee_percentage'), '100')).toEqual({ value: '100.00' })
    expect(normalizeAttribute(field('client', 'fee_percentage'), '100,00')).toEqual({ value: '100.00' })
  })

  it('rejects a percent above 100 or below 0', () => {
    expect(normalizeAttribute(field('client', 'fee_percentage'), '101'))
      .toEqual({ error: 'Must be between 0 and 100' })
    expect(normalizeAttribute(field('client', 'fee_percentage'), '-1'))
      .toEqual({ error: 'Must be between 0 and 100' })
  })

  it('rejects a percent that is not a number', () => {
    expect(normalizeAttribute(field('client', 'fee_percentage'), 'abc'))
      .toEqual({ error: 'Enter a percentage' })
  })

  it('requires a percent for a required field', () => {
    expect(normalizeAttribute(field('client', 'fee_percentage'), '  ')).toEqual({ error: 'Required' })
  })

  it('returns undefined for an empty optional text', () => {
    const result = normalizeAttribute(field('account_manager', 'name'), '   ')
    expect(result.error).toBeUndefined()
    expect(result.value).toBeUndefined()
  })

  it('requires a non-empty required text and trims what it gets', () => {
    expect(normalizeAttribute(field('candidate', 'first_name'), '  ')).toEqual({ error: 'Required' })
    expect(normalizeAttribute(field('candidate', 'first_name'), ' Mario ')).toEqual({ value: 'Mario' })
  })

  it('accepts only an ISO date', () => {
    expect(normalizeAttribute(field('candidate', 'birth_date'), '2026-03-01')).toEqual({ value: '2026-03-01' })
    expect(normalizeAttribute(field('candidate', 'birth_date'), '01/03/2026'))
      .toEqual({ error: 'Use YYYY-MM-DD' })
    expect(normalizeAttribute(field('candidate', 'birth_date'), '2026-02-30'))
      .toEqual({ error: 'Use YYYY-MM-DD' })
  })

  it('leaves an empty optional date out', () => {
    const result = normalizeAttribute(field('candidate', 'birth_date'), '')
    expect(result.error).toBeUndefined()
    expect(result.value).toBeUndefined()
  })

  it('checks an email only basically', () => {
    expect(normalizeAttribute(field('account_manager', 'email'), 'ops@example.com'))
      .toEqual({ value: 'ops@example.com' })
    expect(normalizeAttribute(field('account_manager', 'email'), 'not-an-email'))
      .toEqual({ error: 'Enter a valid email' })
  })

  it('turns tags into trimmed non-empty strings, keeping their case', () => {
    expect(normalizeAttribute(field('client', 'courtesy_emails'), ' Ops@Example.com, ,billing@x.it '))
      .toEqual({ value: ['Ops@Example.com', 'billing@x.it'] })
    expect(normalizeAttribute(field('client', 'courtesy_emails'), ['a@x.it', ' ']))
      .toEqual({ value: ['a@x.it'] })
  })

  it('returns undefined for empty optional tags', () => {
    const result = normalizeAttribute(field('client', 'courtesy_emails'), '  ')
    expect(result.error).toBeUndefined()
    expect(result.value).toBeUndefined()
  })

  it('normalizes a switch', () => {
    expect(normalizeAttribute(field('client', 'requires_po'), true)).toEqual({ value: true })
    expect(normalizeAttribute(field('client', 'requires_po'), false)).toEqual({ value: false })
    expect(normalizeAttribute(field('client', 'requires_po'), 'true')).toEqual({ value: true })
  })
})

describe('suggestionLabel', () => {
  function suggestion(overrides: Partial<MatchSuggestion> = {}): MatchSuggestion {
    return { id: 'E1', name: 'Acme S.p.A.', score: 0.92, ...overrides }
  }

  it('names an existing entity with its integer score', () => {
    expect(suggestionLabel(suggestion(), () => undefined)).toBe('Acme S.p.A. · 92% · existing')
  })

  it('uses the other match name for an in-file suggestion', () => {
    const inFile = suggestion({ id: null, name: 'Acme Italia', score: 0.55, in_file_match_id: 'M2' })
    expect(suggestionLabel(inFile, id => id === 'M2' ? 'Acme Italia' : undefined))
      .toBe('Acme Italia · 55% · in this file')
  })

  it('falls back to the suggestion name when the match is unknown', () => {
    const inFile = suggestion({ id: null, name: 'Acme Italia', score: 0.55, in_file_match_id: 'M2' })
    expect(suggestionLabel(inFile, () => undefined)).toBe('Acme Italia · 55% · in this file')
  })

  it('floors the score to an integer percent', () => {
    expect(suggestionLabel(suggestion({ score: 0.999 }), () => undefined)).toContain('99%')
  })
})

describe('rowPatch', () => {
  it('drops blank keys and keeps the typed values', () => {
    expect(rowPatch({ 'placement.start_date': '', 'candidate.full_name': 'Mario Rossi' }))
      .toEqual({ values: { 'candidate.full_name': 'Mario Rossi' } })
  })

  it('drops whitespace-only keys', () => {
    expect(rowPatch({ 'placement.ral': '   ', 'placement.start_date': '01/03/2026' }))
      .toEqual({ values: { 'placement.start_date': '01/03/2026' } })
  })

  it('sends no values when every input is blank', () => {
    expect(rowPatch({ 'placement.start_date': '' })).toEqual({})
  })

  it('marks a skip', () => {
    expect(rowPatch({}, true)).toEqual({ skip: true })
  })

  it('combines values and a skip', () => {
    expect(rowPatch({ 'placement.start_date': '01/03/2026' }, true))
      .toEqual({ values: { 'placement.start_date': '01/03/2026' }, skip: true })
  })
})

describe('createPendingTracker', () => {
  it('tracks matches independently and refuses a duplicate start', () => {
    const tracker = createPendingTracker()
    expect(tracker.start('A')).toBe(true)
    expect(tracker.isPending('A')).toBe(true)
    expect(tracker.start('A')).toBe(false)
    expect(tracker.start('B')).toBe(true)

    tracker.finish('A')
    expect(tracker.isPending('A')).toBe(false)
    expect(tracker.isPending('B')).toBe(true)

    tracker.finish('B')
    expect(tracker.isPending('B')).toBe(false)
  })

  it('finishing an unknown id is harmless', () => {
    const tracker = createPendingTracker()
    tracker.finish('never')
    expect(tracker.isPending('never')).toBe(false)
  })
})

describe('mergeRowFormValues', () => {
  const fields = [{ key: 'a', raw: 'A' }, { key: 'b', raw: 'B' }]

  it('keeps the values when the field set and raws are unchanged', () => {
    expect(mergeRowFormValues({ a: 'typed', b: 'B' }, new Set(['a']), fields))
      .toEqual({ a: 'typed', b: 'B' })
  })

  it('takes a new raw for an untouched field', () => {
    expect(mergeRowFormValues({ a: 'A', b: 'B' }, new Set(['a']), [{ key: 'a', raw: 'A' }, { key: 'b', raw: 'B2' }]))
      .toEqual({ a: 'A', b: 'B2' })
  })

  it('keeps the user value for a dirty field even when its raw changed', () => {
    expect(mergeRowFormValues({ a: 'typed', b: 'B' }, new Set(['a']), [{ key: 'a', raw: 'A2' }, { key: 'b', raw: 'B' }]))
      .toEqual({ a: 'typed', b: 'B' })
  })

  it('drops a removed field', () => {
    expect(mergeRowFormValues({ a: 'A', b: 'typed' }, new Set(['b']), [{ key: 'a', raw: 'A' }]))
      .toEqual({ a: 'A' })
  })

  it('prefills an added field', () => {
    expect(mergeRowFormValues({ a: 'typed' }, new Set(['a']), [{ key: 'a', raw: 'A' }, { key: 'c', raw: 'C' }]))
      .toEqual({ a: 'typed', c: 'C' })
  })

  it('a dirty key that is not in prev falls back to the raw', () => {
    expect(mergeRowFormValues({}, new Set(['a']), [{ key: 'a', raw: 'A' }])).toEqual({ a: 'A' })
  })
})

describe('decisionTargetLabel', () => {
  const suggestions: MatchSuggestion[] = [
    { id: 'E1', name: 'Acme S.p.A.', score: 0.92 },
    { id: 'E2', name: 'Delta S.p.A.', score: 0.8 },
  ]

  function ctx(overrides: Partial<Parameters<typeof decisionTargetLabel>[1]> = {}) {
    return {
      matchName: () => undefined,
      suggestions,
      entityName: () => undefined,
      ...overrides,
    }
  }

  it('a link prefers the suggestion it came from', () => {
    expect(decisionTargetLabel(
      m('M1', { decision: 'link', matched_id: 'E1' }),
      ctx({ entityName: () => 'Fetched name' }),
    )).toBe('Acme S.p.A.')
  })

  it('a link falls back to the fetched entity name', () => {
    expect(decisionTargetLabel(
      m('M1', { decision: 'link', matched_id: 'E9' }),
      ctx({ entityName: id => id === 'E9' ? 'Epsilon Srl' : undefined }),
    )).toBe('Epsilon Srl')
  })

  it('a link falls back to the raw id', () => {
    expect(decisionTargetLabel(m('M1', { decision: 'link', matched_id: 'E9' }), ctx())).toBe('E9')
  })

  it('a merge uses the other match name', () => {
    expect(decisionTargetLabel(
      m('M1', { decision: 'merge', merged_into: 'M2' }),
      ctx({ matchName: id => id === 'M2' ? 'Acme Italia' : undefined }),
    )).toBe('Acme Italia')
  })

  it('a merge falls back to the other match id', () => {
    expect(decisionTargetLabel(m('M1', { decision: 'merge', merged_into: 'M2' }), ctx())).toBe('M2')
  })

  it('pending and create have no target', () => {
    expect(decisionTargetLabel(m('M1'), ctx())).toBeUndefined()
    expect(decisionTargetLabel(m('M1', { decision: 'create', matched_id: 'E1' }), ctx())).toBeUndefined()
  })

  it('a link without a matched id has no target', () => {
    expect(decisionTargetLabel(m('M1', { decision: 'link', matched_id: null }), ctx())).toBeUndefined()
  })
})


describe('pendingFirst', () => {
  it('keeps pending matches before decided ones, stable inside each group', () => {
    const list = [
      m('A', { decision: 'link' }),
      m('B', { decision: 'pending' }),
      m('C', { decision: 'merge' }),
      m('D', { decision: 'pending' }),
      m('E', { decision: 'create' }),
    ]
    const sorted = pendingFirst(list)
    expect(sorted.map(item => item.id)).toEqual(['B', 'D', 'A', 'C', 'E'])
    expect(sorted).not.toBe(list)
    expect(list.map(item => item.id)).toEqual(['A', 'B', 'C', 'D', 'E'])
  })

  it('is a no-op on an empty list', () => {
    expect(pendingFirst([])).toEqual([])
  })
})

describe('normalizeMatchStage', () => {
  it('accepts the two valid stage values', () => {
    expect(normalizeMatchStage('missing', 3)).toBe('missing')
    expect(normalizeMatchStage('matches', 3)).toBe('matches')
    expect(normalizeMatchStage('missing', 0)).toBe('missing')
    expect(normalizeMatchStage('matches', 0)).toBe('matches')
  })

  it('defaults to missing when there are rows to review', () => {
    expect(normalizeMatchStage(undefined, 2)).toBe('missing')
    expect(normalizeMatchStage('', 2)).toBe('missing')
    expect(normalizeMatchStage('bogus', 2)).toBe('missing')
    expect(normalizeMatchStage(['matches'], 2)).toBe('missing')
    expect(normalizeMatchStage(undefined, null)).toBe('missing')
  })

  it('defaults to matches when no row needs review', () => {
    expect(normalizeMatchStage(undefined, 0)).toBe('matches')
    expect(normalizeMatchStage('bogus', 0)).toBe('matches')
  })
})
