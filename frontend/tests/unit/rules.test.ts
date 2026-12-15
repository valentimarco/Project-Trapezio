import { describe, expect, it } from 'vitest'
import type { Rule, RuleSetInput, RuleType, RuleTypeInfo } from '../../app/types'
import {
  canAdd,
  canSaveRules,
  courtesyEmails,
  describeRules,
  isDirty,
  moveRule,
  newRule,
  ruleFieldErrors,
  rulesToInput,
  typeLabel,
  validateRules,
} from '../../app/utils/rules'
import { dropIndex } from '../../app/composables/useRuleDnd'

/**
 * The client rule builder's pure helpers: block defaults, palette limits,
 * immutable reordering, the read-back sentence, server field-error mapping,
 * strict PUT bodies, the client-side pre-check and dirty comparison.
 */

function r(id: string): Rule {
  return { id, type: 'require_po' }
}

const types = [
  { type: 'courtesy_copies', max_per_client: 1 },
  { type: 'require_external_id', max_per_client: 3 },
  { type: 'payment_terms', max_per_client: 1 },
  { type: 'billing_date', max_per_client: 1 },
  { type: 'require_po', max_per_client: 1 },
] as RuleTypeInfo[]

describe('newRule', () => {
  it('returns the contract defaults for every block type', () => {
    expect(newRule('courtesy_copies')).toEqual({ type: 'courtesy_copies', emails: [] })
    expect(newRule('require_external_id')).toEqual({ type: 'require_external_id', key: 'crm_id', label: 'CRM id' })
    expect(newRule('payment_terms')).toEqual({ type: 'payment_terms', days: 30 })
    expect(newRule('billing_date')).toEqual({ type: 'billing_date', anchor: 'start_date', offset_days: 0 })
    expect(newRule('require_po')).toEqual({ type: 'require_po' })
  })

  it('never carries an id on create', () => {
    for (const type of ['courtesy_copies', 'require_external_id', 'payment_terms', 'billing_date', 'require_po'] as RuleType[]) {
      expect('id' in newRule(type)).toBe(false)
    }
  })
})

describe('describeRules', () => {
  it('describe full set', () => {
    expect(describeRules('Acme', [
      { type: 'billing_date', anchor: 'start_date', offset_days: 15 }, { type: 'require_external_id', key: 'crm_id', label: 'CRM id' },
      { type: 'payment_terms', days: 30 }, { type: 'courtesy_copies', emails: ['a@x.it', 'b@x.it'] }] as Rule[]))
      .toBe('An invoice for Acme becomes Ready when the billing date (start date + 15 days) is reached and the CRM id is filled. Due 30 days after issue. Copies to 2 addresses.')
  })

  it('describe empty', () => {
    expect(describeRules('Acme', [])).toBe('An invoice for Acme becomes Ready as soon as its data is complete.')
  })

  it('negative offset and one address', () => {
    expect(describeRules('B', [{ type: 'billing_date', anchor: 'signed_at', offset_days: -5 }, { type: 'courtesy_copies', emails: ['a@x.it'] }] as Rule[]))
      .toBe('An invoice for B becomes Ready when the billing date (signing date − 5 days) is reached. Copies to 1 address.')
  })

  it('zero offset has no sign and no days suffix', () => {
    expect(describeRules('Acme', [{ type: 'billing_date', anchor: 'start_date', offset_days: 0 }] as Rule[]))
      .toBe('An invoice for Acme becomes Ready when the billing date (start date) is reached.')
  })

  it('positive signed_at offset uses a plus sign and the signing date anchor', () => {
    expect(describeRules('Acme', [{ type: 'billing_date', anchor: 'signed_at', offset_days: 3 }] as Rule[]))
      .toBe('An invoice for Acme becomes Ready when the billing date (signing date + 3 days) is reached.')
  })

  it('uses U+2212 for a negative offset', () => {
    const text = describeRules('Acme', [{ type: 'billing_date', anchor: 'start_date', offset_days: -10 }] as Rule[])
    expect(text).toContain('start date \u2212 10 days')
    expect(text).not.toContain('start date - 10 days')
  })

  it('describes each gating block alone', () => {
    expect(describeRules('Acme', [{ type: 'require_external_id', key: 'vat', label: 'VAT number' }] as Rule[]))
      .toBe('An invoice for Acme becomes Ready when the VAT number is filled.')
    expect(describeRules('Acme', [{ type: 'require_po' }] as Rule[]))
      .toBe('An invoice for Acme becomes Ready when a PO number is set.')
  })

  it('describes non-gating blocks after sentence 1', () => {
    expect(describeRules('Acme', [{ type: 'payment_terms', days: 28 }] as Rule[]))
      .toBe('An invoice for Acme becomes Ready as soon as its data is complete. Due 28 days after issue.')
    expect(describeRules('Acme', [{ type: 'courtesy_copies', emails: ['a@x.it', 'b@x.it'] }] as Rule[]))
      .toBe('An invoice for Acme becomes Ready as soon as its data is complete. Copies to 2 addresses.')
  })

  it('pluralises one address and several addresses', () => {
    expect(describeRules('Acme', [{ type: 'courtesy_copies', emails: ['a@x.it'] }] as Rule[])).toContain('Copies to 1 address.')
    expect(describeRules('Acme', [{ type: 'courtesy_copies', emails: ['a@x.it', 'b@x.it', 'c@x.it'] }] as Rule[])).toContain('Copies to 3 addresses.')
  })

  it('lists gating parts in list order, including duplicate external ids', () => {
    expect(describeRules('Acme', [
      { type: 'require_external_id', key: 'crm_id', label: 'CRM id' },
      { type: 'require_po' },
    ] as Rule[])).toBe('An invoice for Acme becomes Ready when the CRM id is filled and a PO number is set.')
    expect(describeRules('Acme', [
      { type: 'require_external_id', key: 'crm_id', label: 'CRM id' },
      { type: 'require_external_id', key: 'po_ref', label: 'PO ref' },
    ] as Rule[])).toBe('An invoice for Acme becomes Ready when the CRM id is filled and the PO ref is filled.')
    expect(describeRules('Acme', [
      { type: 'require_po' },
      { type: 'billing_date', anchor: 'start_date', offset_days: 0 },
      { type: 'payment_terms', days: 31 },
      { type: 'require_external_id', key: 'crm_id', label: 'CRM id' },
      { type: 'courtesy_copies', emails: ['a@x.it'] },
    ] as Rule[])).toBe('An invoice for Acme becomes Ready when a PO number is set and the billing date (start date) is reached and the CRM id is filled. Due 31 days after issue. Copies to 1 address.')
  })

  it('payment terms always precede courtesy copies', () => {
    expect(describeRules('Acme', [
      { type: 'courtesy_copies', emails: ['a@x.it', 'b@x.it'] },
      { type: 'payment_terms', days: 30 },
    ] as Rule[])).toBe('An invoice for Acme becomes Ready as soon as its data is complete. Due 30 days after issue. Copies to 2 addresses.')
  })
})

describe('courtesyEmails', () => {
  it('keeps the typed list as the input while the model only gets valid addresses', () => {
    expect(courtesyEmails(['ok@x.it', ' bad', 'two@x.it '])).toEqual({
      input: ['ok@x.it', 'bad', 'two@x.it'],
      valid: ['ok@x.it', 'two@x.it'],
      error: 'Enter a valid email',
    })
  })

  it('clears the error once every entry is valid', () => {
    expect(courtesyEmails(['ok@x.it'])).toEqual({
      input: ['ok@x.it'],
      valid: ['ok@x.it'],
      error: '',
    })
  })
})

describe('canAdd', () => {
  it('canAdd respects max_per_client', () => {
    const list = [{ type: 'payment_terms', max_per_client: 1 }, { type: 'require_external_id', max_per_client: 3 }] as RuleTypeInfo[]
    expect(canAdd('payment_terms', [newRule('payment_terms')], list)).toBe(false)
    expect(canAdd('require_external_id', [newRule('require_external_id')], list)).toBe(true)
  })

  it('counts all existing blocks of the type against the limit', () => {
    const rules: Rule[] = [
      newRule('require_external_id'),
      newRule('require_external_id'),
      newRule('require_external_id'),
    ]
    expect(canAdd('require_external_id', rules.slice(0, 2), types)).toBe(true)
    expect(canAdd('require_external_id', rules, types)).toBe(false)
    expect(canAdd('require_po', [], types)).toBe(true)
  })

  it('is false for an unknown type or absent catalogue entry', () => {
    expect(canAdd('unknown' as RuleType, [], types)).toBe(false)
    expect(canAdd('require_po', [], [])).toBe(false)
  })
})

describe('ruleFieldErrors', () => {
  it('field errors by index', () => {
    expect(ruleFieldErrors({ 'rules[2].emails': 'at least one' })).toEqual({ 2: { emails: 'at least one' } })
  })

  it('maps a whole-block field to _ and top-level fields to index -1', () => {
    expect(ruleFieldErrors({
      'rules[0].key': 'bad key',
      'rules[0].label': 'required',
      'rules[2]': 'unknown block',
      template_id: 'no template',
      rules: 'not a list',
    })).toEqual({
      0: { key: 'bad key', label: 'required' },
      2: { _: 'unknown block' },
      [-1]: { _: 'not a list' },
    })
  })

  it('keeps template_id at index -1 when it is the only top-level error', () => {
    expect(ruleFieldErrors({ template_id: 'no template' })).toEqual({ [-1]: { _: 'no template' } })
  })

  it('returns an empty object for no fields', () => {
    expect(ruleFieldErrors({})).toEqual({})
  })
})

describe('moveRule', () => {
  it('moveRule', () => {
    expect(moveRule([r('a'), r('b'), r('c')], 2, 0).map(x => x.id)).toEqual(['c', 'a', 'b'])
  })

  it('is immutable', () => {
    const list = [r('a'), r('b'), r('c')]
    const moved = moveRule(list, 0, 2)
    expect(moved.map(x => x.id)).toEqual(['b', 'c', 'a'])
    expect(list.map(x => x.id)).toEqual(['a', 'b', 'c'])
    expect(moved).not.toBe(list)
  })

  it('clamps out-of-range indices', () => {
    expect(moveRule([r('a'), r('b'), r('c')], -5, 99).map(x => x.id)).toEqual(['b', 'c', 'a'])
    expect(moveRule([r('a'), r('b'), r('c')], 99, -5).map(x => x.id)).toEqual(['c', 'a', 'b'])
  })

  it('returns content-identical (same reference) for from === to or an empty list', () => {
    const list = [r('a'), r('b')]
    expect(moveRule(list, 1, 1)).toBe(list)
    const empty: Rule[] = []
    expect(moveRule(empty, 0, 0)).toBe(empty)
  })
})

describe('typeLabel', () => {
  it('returns a readable label for every type', () => {
    expect(typeLabel('courtesy_copies')).toBe('Courtesy copies')
    expect(typeLabel('require_external_id')).toBe('Require external id')
    expect(typeLabel('payment_terms')).toBe('Payment terms')
    expect(typeLabel('billing_date')).toBe('Billing date')
    expect(typeLabel('require_po')).toBe('Require PO')
  })
})

describe('validateRules', () => {
  const valid: Rule[] = [
    { type: 'billing_date', anchor: 'signed_at', offset_days: -365 },
    { type: 'require_external_id', key: 'crm_id', label: 'CRM id' },
    { type: 'payment_terms', days: 30 },
    { type: 'courtesy_copies', emails: ['a@x.it'] },
    { type: 'require_po' },
  ]

  it('accepts a valid rule set including the boundary offset', () => {
    expect(validateRules(valid)).toEqual({})
    expect(validateRules([{ type: 'billing_date', anchor: 'start_date', offset_days: 365 }])).toEqual({})
  })

  it('requires at least one courtesy email', () => {
    expect(validateRules([{ type: 'courtesy_copies', emails: [] }])).toEqual({ 0: { emails: expect.any(String) } })
  })

  it('rejects malformed courtesy emails', () => {
    expect(validateRules([{ type: 'courtesy_copies', emails: ['ok@x.it', 'not-an-email'] }])).toEqual({ 0: { emails: expect.any(String) } })
    expect(validateRules([{ type: 'courtesy_copies', emails: ['a@b'] }])).toEqual({ 0: { emails: expect.any(String) } })
  })

  it('checks the external id key pattern and label', () => {
    expect(validateRules([{ type: 'require_external_id', key: 'CRM', label: 'CRM' }])).toEqual({ 0: { key: expect.any(String) } })
    expect(validateRules([{ type: 'require_external_id', key: '1abc', label: 'CRM' }])).toEqual({ 0: { key: expect.any(String) } })
    expect(validateRules([{ type: 'require_external_id', key: 'a'.repeat(41), label: 'CRM' }])).toEqual({ 0: { key: expect.any(String) } })
    expect(validateRules([{ type: 'require_external_id', key: 'a', label: 'CRM' }])).toEqual({})
    expect(validateRules([{ type: 'require_external_id', key: 'crm_id', label: '   ' }])).toEqual({ 0: { label: expect.any(String) } })
    expect(validateRules([{ type: 'require_external_id', key: 'crm_id', label: 'x'.repeat(101) }])).toEqual({ 0: { label: expect.any(String) } })
    expect(validateRules([{ type: 'require_external_id', key: 'crm_id', label: 'x'.repeat(100) }])).toEqual({})
  })

  it('accepts only 28, 30 or 31 payment days', () => {
    expect(validateRules([{ type: 'payment_terms', days: 28 }])).toEqual({})
    expect(validateRules([{ type: 'payment_terms', days: 29 } as unknown as Rule])).toEqual({ 0: { days: expect.any(String) } })
  })

  it('checks billing date anchor and integer offset range', () => {
    expect(validateRules([{ type: 'billing_date', anchor: 'start_date', offset_days: 1.5 }])).toEqual({ 0: { offset_days: expect.any(String) } })
    expect(validateRules([{ type: 'billing_date', anchor: 'start_date', offset_days: -366 }])).toEqual({ 0: { offset_days: expect.any(String) } })
    expect(validateRules([{ type: 'billing_date', anchor: 'start_date', offset_days: 366 }])).toEqual({ 0: { offset_days: expect.any(String) } })
    expect(validateRules([{ type: 'billing_date', anchor: 'other' as never, offset_days: 0 }])).toEqual({ 0: { anchor: expect.any(String) } })
  })

  it('reports errors by block index', () => {
    const errors = validateRules([
      { type: 'require_po' },
      { type: 'courtesy_copies', emails: [] },
      { type: 'payment_terms', days: 29 } as unknown as Rule,
    ])
    expect(Object.keys(errors).sort()).toEqual(['1', '2'])
    expect(errors[1]).toHaveProperty('emails')
    expect(errors[2]).toHaveProperty('days')
  })
})

describe('rulesToInput', () => {
  it('sends template_id and only schema keys, keeping ids when present', () => {
    const dirtyRules = [
      { id: 'id-1', type: 'billing_date', anchor: 'start_date', offset_days: 15, extra: 'drop' },
      { type: 'require_external_id', key: 'crm_id', label: 'CRM id', foo: 1 },
      { id: 'id-3', type: 'payment_terms', days: 30, bar: true },
      { type: 'courtesy_copies', emails: ['a@x.it'], baz: [] },
      { id: 'id-5', type: 'require_po', nope: 'x' },
    ] as unknown as Rule[]
    const input = rulesToInput(dirtyRules, 'tpl-1')
    expect(input).toEqual({
      template_id: 'tpl-1',
      rules: [
        { id: 'id-1', type: 'billing_date', anchor: 'start_date', offset_days: 15 },
        { type: 'require_external_id', key: 'crm_id', label: 'CRM id' },
        { id: 'id-3', type: 'payment_terms', days: 30 },
        { type: 'courtesy_copies', emails: ['a@x.it'] },
        { id: 'id-5', type: 'require_po' },
      ],
    } satisfies RuleSetInput)
    expect(Object.keys(input).sort()).toEqual(['rules', 'template_id'])
    expect(Object.keys(input.rules[0]!).sort()).toEqual(['anchor', 'id', 'offset_days', 'type'])
    expect(Object.keys(input.rules[1]!).sort()).toEqual(['key', 'label', 'type'])
    expect(Object.keys(input.rules[3]!).sort()).toEqual(['emails', 'type'])
    expect(Object.keys(input.rules[4]!).sort()).toEqual(['id', 'type'])
  })

  it('keeps template_id null and clones email lists', () => {
    const emails = ['a@x.it']
    const rule: Rule = { type: 'courtesy_copies', emails }
    const input = rulesToInput([rule], null)
    expect(input.template_id).toBeNull()
    expect(input.rules[0]).toEqual({ type: 'courtesy_copies', emails: ['a@x.it'] })
    const sentEmails = (input.rules[0] as { emails: string[] }).emails
    expect(sentEmails).not.toBe(emails)
    sentEmails.push('b@x.it')
    expect(emails).toEqual(['a@x.it'])
  })

  it('omits id when absent or undefined', () => {
    const input = rulesToInput([{ type: 'require_po', id: undefined } as unknown as Rule], null)
    expect('id' in input.rules[0]!).toBe(false)
  })
})

describe('isDirty', () => {
  it('compares deeply and ignores key order', () => {
    const a: Rule[] = [{ id: '1', type: 'billing_date', anchor: 'start_date', offset_days: 5 }]
    const b: Rule[] = [{ type: 'billing_date', offset_days: 5, anchor: 'start_date', id: '1' }]
    expect(isDirty(a, null, b, null)).toBe(false)
  })

  it('is true when rules or the template differ', () => {
    const a: Rule[] = [newRule('require_po')]
    expect(isDirty(a, null, [newRule('require_po')], 'tpl')).toBe(true)
    expect(isDirty(a, null, [], null)).toBe(true)
    expect(isDirty([{ type: 'courtesy_copies', emails: ['a@x.it'] }], null, [{ type: 'courtesy_copies', emails: ['b@x.it'] }], null)).toBe(true)
  })

  it('treats cloned equal drafts as clean', () => {
    const a: Rule[] = [
      newRule('courtesy_copies'),
      { type: 'billing_date', anchor: 'signed_at', offset_days: -2 },
    ]
    const b = JSON.parse(JSON.stringify(a)) as Rule[]
    expect(isDirty(a, 'tpl', b, 'tpl')).toBe(false)
    expect(isDirty([], null, [], null)).toBe(false)
  })
})

describe('canSaveRules', () => {
  const none = {}
  const someErrors = { 0: { emails: 'At least one email is required' } }

  it.each([
    ['saving', { saving: true, dirty: true, configured: true, errors: none }, false],
    ['saving and unconfigured', { saving: true, dirty: true, configured: false, errors: none }, false],
    ['clean and configured', { saving: false, dirty: false, configured: true, errors: none }, false],
    ['clean and unconfigured', { saving: false, dirty: false, configured: false, errors: none }, true],
    ['dirty with validation errors', { saving: false, dirty: true, configured: true, errors: someErrors }, false],
    ['dirty with validation errors and unconfigured', { saving: false, dirty: true, configured: false, errors: someErrors }, false],
    ['dirty with no validation errors', { saving: false, dirty: true, configured: true, errors: none }, true],
  ])('%s → %s', (_label, state, expected) => {
    expect(canSaveRules(state)).toBe(expected)
  })
})

describe('dropIndex', () => {
  it('resolves a drop target within the list bounds', () => {
    expect(dropIndex(0, 2, 3)).toBe(2)
    expect(dropIndex(2, 0, 3)).toBe(0)
    expect(dropIndex(1, 99, 3)).toBe(2)
    expect(dropIndex(1, -5, 3)).toBe(0)
  })

  it('returns null for a missing source or an empty list', () => {
    expect(dropIndex(null, 0, 3)).toBeNull()
    expect(dropIndex(0, 0, 0)).toBeNull()
    expect(dropIndex(5, 1, 3)).toBeNull()
    expect(dropIndex(-1, 1, 3)).toBeNull()
  })
})
