import { describe, expect, it } from 'vitest'
import type { Invoice, InvoiceCharge, MissingItem, RuleCheck } from '../../app/types'
import {
  chargeFormSeed,
  chargeInput,
  clientIdFromKey,
  deleteConfirmText,
  fillPayload,
  INVOICE_POLL_MAX_MS,
  invoiceActions,
  mergeNotesPoSeed,
  missingInputKind,
  patchInput,
  pollExpired,
  ruleCheckLine,
  sendConfirmText,
  shouldPollInvoice,
} from '../../app/utils/invoice'

/**
 * Task 17's invoice editor helpers: the lifecycle action matrix, the
 * missing-item fill payload (money/percent strings normalized, every bad
 * field collected), the charge and notes/PO bodies, the confirmation texts
 * and the client_setup key parser. Nothing here computes a billing value:
 * the helpers only validate and normalize what a person typed and shape the
 * contract's exact request bodies.
 */

function inv(over: Partial<Invoice> = {}): Invoice {
  return {
    id: 'inv-1',
    client_id: 'client-1',
    client_name: 'Beta Srl',
    number: null,
    kind: 'placement',
    status: 'blocked',
    billing_date: null,
    due_date: null,
    period_start: null,
    period_end: null,
    po_number: null,
    template_id: null,
    fields: {},
    missing: [],
    rule_checks: [],
    delivery: { status: 'not_sent', to: null, cc: [], attempted_at: null, sent_at: null, error: null },
    issued_at: null,
    paid_at: null,
    overdue: false,
    notes: null,
    audit_reason: null,
    import_job_id: null,
    billing_run_id: null,
    total: '0.00',
    calculated_at: null,
    charges: [],
    created_at: '2026-12-01T07:00:02Z',
    updated_at: '2026-12-01T07:00:03Z',
    ...over,
  }
}

function mi(
  key: string,
  kind: MissingItem['kind'],
  input: MissingItem['input'],
  over: Partial<MissingItem> = {},
): MissingItem {
  return {
    key,
    kind,
    label: key,
    input,
    source: null,
    rule_id: null,
    current_value: null,
    ...over,
  }
}

function charge(over: Partial<InvoiceCharge> = {}): InvoiceCharge {
  return {
    id: 'ch-1',
    invoice_id: 'inv-1',
    placement_id: null,
    subscription_id: null,
    source: 'manual',
    description: 'Additional consulting',
    amount: '200.00',
    calculation: null,
    overridden: false,
    audit_reason: null,
    created_at: '2026-12-01T07:00:02Z',
    updated_at: '2026-12-01T07:00:03Z',
    ...over,
  }
}

function check(over: Partial<RuleCheck> = {}): RuleCheck {
  return {
    rule_id: null,
    type: 'client_configured',
    passed: true,
    message: 'Billing rules are configured for this client',
    ...over,
  }
}

describe('invoiceActions', () => {
  it('actions by status', () => {
    expect(invoiceActions(inv({ status: 'blocked' }))).toMatchObject({
      send: false,
      sendReason: 'Fill what is missing first',
      fill: true,
      editLines: true,
      delete: true,
      markPaid: false,
      markUnpaid: false,
    })
    expect(invoiceActions(inv({ status: 'ready_for_review' }))).toMatchObject({
      send: true,
      delete: true,
      fill: true,
      editLines: true,
      markPaid: false,
      markUnpaid: false,
    })
    expect(invoiceActions(inv({
      status: 'ready_for_review',
      delivery: { status: 'queued' } as any,
    }))).toMatchObject({ send: false, sendReason: 'Sending…' })
    expect(invoiceActions(inv({ status: 'issued' }))).toMatchObject({
      send: false,
      markPaid: true,
      delete: false,
      fill: false,
      editLines: false,
    })
    expect(invoiceActions(inv({ status: 'paid' }))).toMatchObject({
      markPaid: false,
      markUnpaid: true,
      send: false,
      delete: false,
      fill: false,
      editLines: false,
    })
  })

  it('an overdue issued invoice can still be marked paid', () => {
    const actions = invoiceActions(inv({ status: 'issued', overdue: true }))
    expect(actions.markPaid).toBe(true)
    expect(actions.delete).toBe(false)
  })

  it('a failed delivery on a ready invoice retries the send', () => {
    const actions = invoiceActions(inv({
      status: 'ready_for_review',
      delivery: { status: 'failed', to: null, cc: [], attempted_at: null, sent_at: null, error: 'SMTP refused' },
    }))
    expect(actions.send).toBe(true)
    expect(actions.sendReason).toBeUndefined()
    expect(actions.sendLabel).toBe('Retry send')
    expect(invoiceActions(inv({ status: 'ready_for_review' })).sendLabel).toBe('Send')
  })

  it('send is enabled only on a ready invoice whose delivery is not queued', () => {
    const ready = invoiceActions(inv({ status: 'ready_for_review' }))
    expect(ready.sendReason).toBeUndefined()
    expect(ready.sendLabel).toBe('Send')
    expect(ready.send).toBe(true)
  })
})

describe('fillPayload', () => {
  it('fill payload normalizes money and skips client_setup/empty', () => {
    const items = [
      mi('placement:P:ral', 'owned_field', 'money'),
      mi('fields.crm_id', 'invoice_field', 'text'),
      mi('client:C:rules', 'client_setup', null),
      mi('fields.x', 'invoice_field', 'text'),
    ]
    expect(fillPayload(items, {
      'placement:P:ral': '35.000,00',
      'fields.crm_id': ' CRM-1 ',
      'fields.x': '',
    })).toEqual({
      values: [
        { key: 'placement:P:ral', value: '35000.00' },
        { key: 'fields.crm_id', value: 'CRM-1' },
      ],
    })
  })

  it('fill payload rejects bad money', () => {
    expect(fillPayload(
      [mi('placement:P:ral', 'owned_field', 'money')],
      { 'placement:P:ral': '35k' },
    )).toEqual({ errors: { 'placement:P:ral': 'Not a valid amount' } })
  })

  it('skips whitespace values, input-less items and keys that are not missing items', () => {
    const items = [
      mi('fields.a', 'invoice_field', 'text'),
      mi('fields.b', 'invoice_field', null),
      mi('client:C:rules', 'client_setup', null),
    ]
    expect(fillPayload(items, {
      'fields.a': '   ',
      'fields.b': 'ignored',
      'client:C:rules': 'ignored',
      'fields.unknown': 'ignored',
    })).toEqual({ values: [] })
  })

  it('normalizes percent through normalizeAttribute and validates the 0-100 range', () => {
    const pct = mi('fields.rate', 'invoice_field', 'percent')
    expect(fillPayload([pct], { 'fields.rate': '15,50' })).toEqual({
      values: [{ key: 'fields.rate', value: '15.50' }],
    })
    expect(fillPayload([pct], { 'fields.rate': '101' })).toEqual({
      errors: { 'fields.rate': 'Must be between 0 and 100' },
    })
    expect(fillPayload([pct], { 'fields.rate': 'abc' })).toEqual({
      errors: { 'fields.rate': 'Enter a percentage' },
    })
  })

  it('validates a strict ISO date and a basic email', () => {
    const items = [
      mi('placement:P:start_date', 'owned_field', 'date'),
      mi('fields.email', 'invoice_field', 'email'),
    ]
    expect(fillPayload(items, {
      'placement:P:start_date': '2026-03-01',
      'fields.email': ' a@b.co ',
    })).toEqual({
      values: [
        { key: 'placement:P:start_date', value: '2026-03-01' },
        { key: 'fields.email', value: 'a@b.co' },
      ],
    })
    expect(fillPayload([mi('placement:P:start_date', 'owned_field', 'date')], {
      'placement:P:start_date': '2026-02-30',
    })).toEqual({ errors: { 'placement:P:start_date': 'Use YYYY-MM-DD' } })
    expect(fillPayload([mi('fields.email', 'invoice_field', 'email')], {
      'fields.email': 'not-an-email',
    })).toEqual({ errors: { 'fields.email': 'Enter a valid email' } })
  })

  it('requires a whole number for int', () => {
    const item = mi('fields.count', 'invoice_field', 'int')
    expect(fillPayload([item], { 'fields.count': ' 3 ' })).toEqual({
      values: [{ key: 'fields.count', value: '3' }],
    })
    expect(fillPayload([item], { 'fields.count': '3.5' })).toEqual({
      errors: { 'fields.count': 'Not a valid whole number' },
    })
  })

  it('collects every bad field instead of stopping at the first', () => {
    const items = [
      mi('placement:P:ral', 'owned_field', 'money'),
      mi('fields.crm_id', 'invoice_field', 'email'),
      mi('fields.count', 'invoice_field', 'int'),
      mi('fields.ok', 'invoice_field', 'text'),
    ]
    expect(fillPayload(items, {
      'placement:P:ral': '35k',
      'fields.crm_id': 'nope',
      'fields.count': '3.5',
      'fields.ok': ' fine ',
    })).toEqual({
      errors: {
        'placement:P:ral': 'Not a valid amount',
        'fields.crm_id': 'Enter a valid email',
        'fields.count': 'Not a valid whole number',
      },
    })
  })
})

describe('missingInputKind', () => {
  it('maps each input kind and treats client_setup and null as none', () => {
    expect(missingInputKind(mi('a', 'owned_field', 'text'))).toBe('text')
    expect(missingInputKind(mi('a', 'owned_field', 'money'))).toBe('money')
    expect(missingInputKind(mi('a', 'owned_field', 'percent'))).toBe('percent')
    expect(missingInputKind(mi('a', 'owned_field', 'date'))).toBe('date')
    expect(missingInputKind(mi('a', 'invoice_field', 'email'))).toBe('email')
    expect(missingInputKind(mi('a', 'invoice_field', 'int'))).toBe('int')
    expect(missingInputKind(mi('client:C:rules', 'client_setup', null))).toBe('none')
    expect(missingInputKind(mi('a', 'invoice_field', null))).toBe('none')
  })
})

describe('clientIdFromKey', () => {
  it('parses rules and template client_setup keys only', () => {
    expect(clientIdFromKey('client:abc-123:rules')).toBe('abc-123')
    expect(clientIdFromKey('client:abc-123:template')).toBe('abc-123')
    expect(clientIdFromKey('client:abc-123:po')).toBeUndefined()
    expect(clientIdFromKey('fields.crm_id')).toBeUndefined()
    expect(clientIdFromKey('placement:P:ral')).toBeUndefined()
    expect(clientIdFromKey('client::rules')).toBeUndefined()
  })
})

describe('chargeInput', () => {
  it('builds the exact ChargeInput with trimmed text and a normalized amount', () => {
    expect(chargeInput({
      description: '  Additional consulting  ',
      amount: '1.234,50',
      audit_reason: '  Client-approved extra work ',
    })).toEqual({
      value: {
        description: 'Additional consulting',
        amount: '1234.50',
        audit_reason: 'Client-approved extra work',
      },
    })
  })

  it('collects validation errors for description, amount and reason', () => {
    expect(chargeInput({ description: '', amount: '35k', audit_reason: '   ' })).toEqual({
      errors: {
        description: 'A description is required',
        amount: 'Not a valid amount',
        audit_reason: 'A reason is required',
      },
    })
  })

  it('enforces the length limits and non-negative amounts', () => {
    expect(chargeInput({
      description: 'x'.repeat(501),
      amount: '-5',
      audit_reason: 'y'.repeat(1001),
    })).toEqual({
      errors: {
        description: 'At most 500 characters',
        amount: 'Not a valid amount',
        audit_reason: 'At most 1000 characters',
      },
    })
  })
})

describe('patchInput', () => {
  it('includes only fields changed against the original and always the reason', () => {
    expect(patchInput(
      { notes: 'New note', po_number: 'PO-1', audit_reason: '  Fix text ' },
      { notes: null, po_number: null },
    )).toEqual({
      value: { notes: 'New note', po_number: 'PO-1', audit_reason: 'Fix text' },
    })
    expect(patchInput(
      { notes: 'Old note', po_number: 'PO-1', audit_reason: 'Same' },
      { notes: 'Old note', po_number: null },
    )).toEqual({
      value: { po_number: 'PO-1', audit_reason: 'Same' },
    })
  })

  it('sends an empty string to clear an originally set field', () => {
    expect(patchInput(
      { notes: '', po_number: '', audit_reason: 'Clear' },
      { notes: 'Old note', po_number: 'PO-1' },
    )).toEqual({
      value: { notes: '', po_number: '', audit_reason: 'Clear' },
    })
  })

  it('requires a reason, reports nothing to save and collects both', () => {
    expect(patchInput(
      { notes: 'A', po_number: '', audit_reason: '  ' },
      { notes: null, po_number: null },
    )).toEqual({ errors: { audit_reason: 'A reason is required' } })
    expect(patchInput(
      { notes: 'A', po_number: '', audit_reason: 'A reason' },
      { notes: 'A', po_number: null },
    )).toEqual({ errors: { _: 'Nothing to save' } })
    expect(patchInput(
      { notes: 'A', po_number: '', audit_reason: '' },
      { notes: 'A', po_number: null },
    )).toEqual({
      errors: {
        audit_reason: 'A reason is required',
        _: 'Nothing to save',
      },
    })
  })
})

describe('ruleCheckLine', () => {
  it('renders every backend message verbatim, including client_configured', () => {
    const passed = check({ passed: true, message: 'Billing rules are configured for this client' })
    const failed = check({ passed: false, message: 'Billing rules are not configured for this client' })
    expect(ruleCheckLine(passed)).toEqual({ icon: 'check', text: passed.message })
    expect(ruleCheckLine(failed)).toEqual({ icon: 'x', text: failed.message })
    expect(ruleCheckLine(failed).text).toBe('Billing rules are not configured for this client')
  })

  it('follows passed for a normal rule check and keeps its message', () => {
    const passed = check({
      rule_id: 'r-1',
      type: 'payment_terms',
      passed: true,
      message: 'Due 30 days after issue',
    })
    const failed = check({
      rule_id: 'r-2',
      type: 'require_external_id',
      passed: false,
      message: 'CRM id is missing',
    })
    expect(ruleCheckLine(passed)).toEqual({ icon: 'check', text: 'Due 30 days after issue' })
    expect(ruleCheckLine(failed)).toEqual({ icon: 'x', text: 'CRM id is missing' })
  })
})

describe('queued-send polling', () => {
  it('polls only while the backend reports delivery queued', () => {
    expect(shouldPollInvoice(inv({
      status: 'ready_for_review',
      delivery: { status: 'queued', to: null, cc: [], attempted_at: null, sent_at: null, error: null },
    }))).toBe(true)
    for (const status of ['sent', 'failed', 'not_sent'] as const) {
      expect(shouldPollInvoice(inv({
        status: 'ready_for_review',
        delivery: { status, to: null, cc: [], attempted_at: null, sent_at: null, error: null },
      }))).toBe(false)
    }
    expect(shouldPollInvoice(inv({ delivery: undefined as any }))).toBe(false)
    expect(shouldPollInvoice(undefined)).toBe(false)
    expect(shouldPollInvoice(null)).toBe(false)
  })

  it('caps the safety poll at five minutes', () => {
    const start = 1_000_000
    expect(INVOICE_POLL_MAX_MS).toBe(5 * 60 * 1000)
    expect(pollExpired(start, start)).toBe(false)
    expect(pollExpired(start, start + INVOICE_POLL_MAX_MS - 1)).toBe(false)
    expect(pollExpired(start, start + INVOICE_POLL_MAX_MS)).toBe(true)
    expect(pollExpired(start, start + INVOICE_POLL_MAX_MS + 1)).toBe(true)
  })
})

describe('chargeFormSeed', () => {
  it('starts the reason empty for add, manual and overridden computed lines', () => {
    expect(chargeFormSeed()).toEqual({ description: '', amount: '', audit_reason: '' })
    expect(chargeFormSeed(null)).toEqual({ description: '', amount: '', audit_reason: '' })

    const manual = charge({ audit_reason: 'Client-approved extra work', amount: '200.00' })
    expect(chargeFormSeed(manual)).toEqual({
      description: 'Additional consulting',
      amount: '200.00',
      audit_reason: '',
    })

    const overridden = charge({
      source: 'placement',
      description: 'Placement fee · Luca Verdi',
      amount: '6600.00',
      overridden: true,
      audit_reason: 'Old override reason',
    })
    expect(chargeFormSeed(overridden)).toEqual({
      description: 'Placement fee · Luca Verdi',
      amount: '6600.00',
      audit_reason: '',
    })
  })

  it('keeps the amount a string and maps a null amount to empty', () => {
    expect(chargeFormSeed(charge({ source: 'placement', amount: null }))).toEqual({
      description: 'Additional consulting',
      amount: '',
      audit_reason: '',
    })
  })
})

describe('mergeNotesPoSeed', () => {
  it('leaves state and seeded untouched when incoming equals seeded', () => {
    const state = { notes: 'Hello', po_number: 'PO-1' }
    const seeded = { notes: 'Hello', po_number: 'PO-1' }
    expect(mergeNotesPoSeed(state, seeded, { notes: 'Hello', po_number: 'PO-1' })).toEqual({
      values: { notes: 'Hello', po_number: 'PO-1' },
      seeded: { notes: 'Hello', po_number: 'PO-1' },
    })
    // A dirty field also survives a refetch that carries the old seeded values.
    expect(mergeNotesPoSeed(
      { notes: 'Typing…', po_number: 'PO-1' },
      seeded,
      { notes: 'Hello', po_number: 'PO-1' },
    )).toEqual({
      values: { notes: 'Typing…', po_number: 'PO-1' },
      seeded: { notes: 'Hello', po_number: 'PO-1' },
    })
  })

  it('adopts a changed incoming value in an untouched field', () => {
    expect(mergeNotesPoSeed(
      { notes: 'Hello', po_number: 'PO-1' },
      { notes: 'Hello', po_number: 'PO-1' },
      { notes: 'Server note', po_number: 'PO-2' },
    )).toEqual({
      values: { notes: 'Server note', po_number: 'PO-2' },
      seeded: { notes: 'Server note', po_number: 'PO-2' },
    })
  })

  it('keeps a dirty field while moving its seeded baseline to the incoming value', () => {
    expect(mergeNotesPoSeed(
      { notes: 'My unsaved note', po_number: 'PO-1' },
      { notes: 'Hello', po_number: 'PO-1' },
      { notes: 'Server changed it', po_number: 'PO-2' },
    )).toEqual({
      values: { notes: 'My unsaved note', po_number: 'PO-2' },
      seeded: { notes: 'Server changed it', po_number: 'PO-2' },
    })
  })

  it('maps null incoming values to empty strings', () => {
    expect(mergeNotesPoSeed(
      { notes: 'Hello', po_number: 'PO-1' },
      { notes: 'Hello', po_number: 'PO-1' },
      { notes: null, po_number: null },
    )).toEqual({
      values: { notes: '', po_number: '' },
      seeded: { notes: '', po_number: '' },
    })
  })

  it('keeps both dirty fields when incoming changes both', () => {
    expect(mergeNotesPoSeed(
      { notes: 'My note', po_number: 'My PO' },
      { notes: 'Old note', po_number: 'Old PO' },
      { notes: 'Server note', po_number: 'Server PO' },
    )).toEqual({
      values: { notes: 'My note', po_number: 'My PO' },
      seeded: { notes: 'Server note', po_number: 'Server PO' },
    })
  })
})

describe('confirmation texts', () => {
  it('sendConfirmText names the agency email and the courtesy copies', () => {
    const delivery = {
      status: 'not_sent' as const,
      to: null,
      cc: ['amministrazione@beta.example', 'direzione@beta.example'],
      attempted_at: null,
      sent_at: null,
      error: null,
    }
    expect(sendConfirmText({ agency_email: 'fatture@agency.example' }, inv({ delivery })))
      .toBe('Send to fatture@agency.example with copies to amministrazione@beta.example, direzione@beta.example?')
    expect(sendConfirmText({ agency_email: 'fatture@agency.example' }, inv({ delivery: { ...delivery, cc: [] } })))
      .toBe('Send to fatture@agency.example with copies to nobody?')
  })

  it('deleteConfirmText states the consequence and how to stop billing', () => {
    expect(deleteConfirmText()).toBe(
      'Delete this invoice? The next calculation recreates it if the charge is still due. To stop billing a fee, change or delete the placement.',
    )
  })
})
