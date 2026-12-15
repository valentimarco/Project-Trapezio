import type { Delivery, Invoice, InvoiceCharge, InvoiceStatus, InvoiceTemplate, MissingItem } from '~/types'

/**
 * Invoices built by `POST /invoices` and changed by
 * `POST/DELETE /invoices/{id}/placements` — the mock's one exception to
 * "nothing is computed". These are pure functions: no msw import, no db,
 * no events. The handler decides the client, the placements, the
 * subscription, the rules and the template; everything here turns them
 * into the contract's `Invoice`, its charges, its `missing` items, its
 * status and a preview rendered with the client's template.
 *
 * Money stays a decimal string in the contract: it is parsed to integer
 * cents here, summed there, and formatted back.
 */

/** The delivery of an invoice that was never sent — the fixtures' literal. */
const NOT_SENT: Delivery = { status: 'not_sent', to: null, cc: [], attempted_at: null, sent_at: null, error: null }

/** The marker of a field the template inserts, and the charges block. */
const FIELD_MARKER = /<span data-field="([^"]*)"><\/span>/g
const CHARGES_BLOCK = '<div data-block="charges"></div>'

const STYLES = 'body{font-family:sans-serif;padding:24px;color:#111}mark{background:#fde68a}table{border-collapse:collapse}td,th{border:1px solid #ccc;padding:4px 8px}'

/** What the builder needs: the client, the optional date, the resolved template and whether the client is configured. */
export interface ManualInvoiceInput {
  clientId: string
  clientName: string
  billingDate: string | null
  templateId: string
  /** The client rule set's `configured` flag. */
  configured: boolean
}

/** Escapes a value before it is put into the preview HTML. */
function escapeHtml(value: string): string {
  return value
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;')
    .replaceAll('\'', '&#39;')
}

/** `0.00` → `€ 0,00`: the mock only swaps the decimal separator, never does float math. */
function euros(money: string): string {
  return `€ ${money.replace('.', ',')}`
}

/**
 * `"35000"`, `"35000.00"`, `"35000,50"` → integer cents; null when the
 * string is not a plain number (no grouping separators are accepted).
 */
export function moneyToCents(s: string): number | null {
  const text = s.replace(/€/g, '').replace(/\s/g, '')
  const match = /^(-?)(\d+)(?:[.,](\d{1,2}))?$/.exec(text)
  if (!match) return null
  const int = Number(match[2])
  if (!Number.isSafeInteger(int)) return null
  const cents = int * 100 + Number((match[3] ?? '').padEnd(2, '0'))
  return match[1] === '-' ? -cents : cents
}

/** Integer cents → the contract's money string: `5250` → `"5250.00"`. */
export function centsToMoney(c: number): string {
  const abs = Math.abs(Math.round(c))
  const dec = String(abs % 100).padStart(2, '0')
  return `${c < 0 ? '-' : ''}${Math.trunc(abs / 100)}.${dec}`
}

/** `feeCents(3500000, '15.00')` → `525000`: the percentage in basis points, rounded once. */
export function feeCents(ralCents: number, feePercentage: string): number {
  const basisPoints = moneyToCents(feePercentage) ?? 0
  return Math.round(ralCents * basisPoints / 10000)
}

/** What a placement charge is built from: the row and the candidate's name. */
export interface PlacementLine {
  id: string
  candidate_name: string
  ral: string | null
  fee_percentage: string
}

/** What a subscription charge is built from: its id and its monthly amount. */
export interface SubscriptionLine {
  id: string
  amount: string
}

/** The candidate name a placement charge's description carries (`Success fee · Mario Rossi`). */
function candidateFromDescription(description: string, placementId: string): string {
  const name = description.split('·')[1]?.trim() ?? ''
  return name !== '' ? name : placementId.slice(0, 8)
}

/**
 * The success fee line of a placement: RAL × fee % in integer cents, or a
 * line with no amount when the RAL is not known yet (the invoice then
 * carries a `placement:<id>:ral` missing item).
 */
export function buildPlacementCharge(opts: { invoiceId: string, placement: PlacementLine, now: string }): InvoiceCharge {
  const { invoiceId, placement, now } = opts
  const ral = placement.ral
  const ralCents = ral === null ? null : moneyToCents(ral)
  let amount: string | null = null
  let calculation: InvoiceCharge['calculation'] = null
  if (ral !== null && ralCents !== null) {
    amount = centsToMoney(feeCents(ralCents, placement.fee_percentage))
    calculation = {
      base: ral,
      percentage: placement.fee_percentage,
      text: `RAL ${ral} × ${placement.fee_percentage}% = ${amount}`,
    }
  } else {
    // No RAL yet: keep the fee % on the line so filling the RAL later can compute it.
    calculation = { base: null, percentage: placement.fee_percentage, text: 'RAL unknown' }
  }
  return {
    id: crypto.randomUUID(),
    invoice_id: invoiceId,
    placement_id: placement.id,
    subscription_id: null,
    source: 'placement',
    description: `Success fee · ${placement.candidate_name}`,
    amount,
    calculation,
    overridden: false,
    audit_reason: null,
    created_at: now,
    updated_at: now,
  }
}

/** The monthly subscription line: its own amount, verbatim. */
export function buildSubscriptionCharge(opts: { invoiceId: string, subscription: SubscriptionLine, now: string }): InvoiceCharge {
  const { invoiceId, subscription, now } = opts
  return {
    id: crypto.randomUUID(),
    invoice_id: invoiceId,
    placement_id: null,
    subscription_id: subscription.id,
    source: 'subscription',
    description: 'Monthly subscription',
    amount: subscription.amount,
    calculation: null,
    overridden: false,
    audit_reason: null,
    created_at: now,
    updated_at: now,
  }
}

/** Sum of the known charge amounts in cents: `"0.00"` when none is known. */
export function sumCharges(charges: InvoiceCharge[]): string {
  let total = 0
  for (const charge of charges) {
    if (charge.amount === null) continue
    total += moneyToCents(charge.amount) ?? 0
  }
  return centsToMoney(total)
}

/** The contract's `kind` from the charges' sources: placements, subscription, both, or neither. */
export function kindFor(charges: InvoiceCharge[]): Invoice['kind'] {
  const placements = charges.some(charge => charge.source === 'placement')
  const subscriptions = charges.some(charge => charge.source === 'subscription')
  if (placements && subscriptions) return 'both'
  if (placements) return 'placement'
  if (subscriptions) return 'subscription'
  return 'manual'
}

/**
 * A full contract `Invoice` with no lines and total 0.00, nothing sent
 * yet; the handler adds the charges, the total and the kind from what was
 * picked.
 */
export function buildManualInvoice(input: ManualInvoiceInput): Invoice {
  const now = new Date().toISOString()
  const configured = input.configured
  return {
    id: crypto.randomUUID(),
    client_id: input.clientId,
    client_name: input.clientName,
    number: null,
    kind: 'manual',
    status: 'blocked',
    billing_date: input.billingDate,
    due_date: null,
    period_start: null,
    period_end: null,
    po_number: null,
    template_id: input.templateId,
    fields: {},
    missing: [],
    rule_checks: [{
      rule_id: null,
      type: 'client_configured',
      passed: configured,
      message: configured ? 'Client billing rules are configured' : 'The client has no saved billing rules',
    }],
    delivery: { ...NOT_SENT, cc: [] },
    issued_at: null,
    paid_at: null,
    overdue: false,
    notes: null,
    audit_reason: null,
    import_job_id: null,
    billing_run_id: null,
    total: '0.00',
    calculated_at: now,
    charges: [],
    created_at: now,
    updated_at: now,
  }
}

/**
 * What still blocks the invoice, computed exactly like a calculated one:
 * the client setup item while the client has no saved rules, then one
 * `invoice_field` item per required template field with no value yet, then
 * one `placement:<id>:ral` `owned_field` item per billed placement whose
 * fee could not be computed.
 */
export function computeMissing(invoice: Invoice, template: InvoiceTemplate, configured: boolean): MissingItem[] {
  const missing: MissingItem[] = []
  if (!configured) {
    missing.push({
      key: `client:${invoice.client_id}:rules`,
      kind: 'client_setup',
      label: 'Billing rules',
      input: null,
      source: null,
      rule_id: null,
      current_value: null,
    })
  }
  for (const field of template.fields) {
    if (!field.required) continue
    const value = invoice.fields[field.key]
    if (typeof value === 'string' && value.trim() !== '') continue
    missing.push({
      key: `fields.${field.key}`,
      kind: 'invoice_field',
      label: field.label,
      input: field.input,
      source: null,
      rule_id: null,
      current_value: null,
    })
  }
  for (const charge of invoice.charges ?? []) {
    if (charge.source !== 'placement' || !charge.placement_id || charge.amount !== null) continue
    missing.push({
      key: `placement:${charge.placement_id}:ral`,
      kind: 'owned_field',
      label: `RAL · ${candidateFromDescription(charge.description, charge.placement_id)}`,
      input: 'money',
      source: { entity: 'placement', id: charge.placement_id, field: 'ral' },
      rule_id: null,
      current_value: null,
    })
  }
  return missing
}

/** `blocked` while anything is missing, else `ready_for_review`. */
export function statusFor(missing: MissingItem[]): InvoiceStatus {
  return missing.length > 0 ? 'blocked' : 'ready_for_review'
}

/** The charges block: the lines as a table with the invoice's total, or the empty marker. */
function chargesHtml(invoice: Invoice): string {
  const rows = invoice.charges ?? []
  if (rows.length === 0) return '<p><em>No lines</em></p>'
  const cells = rows
    .map(row => `<tr><td>${escapeHtml(row.description)}</td><td>${row.amount === null ? '—' : escapeHtml(euros(row.amount))}</td></tr>`)
    .join('')
  return `<table><tr><th>Description</th><th>Amount</th></tr>${cells}<tr><th>Total</th><th>${escapeHtml(euros(invoice.total))}</th></tr></table>`
}

/** The value a `data-field` marker renders with (already escaped or safe markup). */
function fieldValue(key: string, invoice: Invoice, template: InvoiceTemplate, agencyName: string): string {
  if (key === 'agency.name') return escapeHtml(agencyName)
  if (key === 'client.name') return escapeHtml(invoice.client_name)
  if (key === 'invoice.number') return escapeHtml(invoice.number ?? '(assigned on send)')
  if (key === 'invoice.issued_at') return escapeHtml(invoice.issued_at ? invoice.issued_at.slice(0, 10) : '—')
  if (key === 'invoice.due_date') return escapeHtml(invoice.due_date ?? '—')
  if (key === 'invoice.total') return escapeHtml(euros(invoice.total))
  if (key.startsWith('fields.')) {
    const fieldKey = key.slice('fields.'.length)
    const value = invoice.fields[fieldKey]
    const label = template.fields.find(field => field.key === fieldKey)?.label ?? fieldKey
    if (typeof value === 'string' && value.trim() !== '') return escapeHtml(value)
    return `<mark>[${escapeHtml(label)}]</mark>`
  }
  return escapeHtml('—')
}

/** A complete HTML document for the manual invoice, rendered with its template. */
export function renderManualPreview(opts: { invoice: Invoice, template: InvoiceTemplate, agencyName: string }): string {
  const { invoice, template, agencyName } = opts
  const body = template.body_html
    .replaceAll(CHARGES_BLOCK, chargesHtml(invoice))
    .replace(FIELD_MARKER, (_, key: string) => fieldValue(key, invoice, template, agencyName))
  return `<!doctype html><html><head><meta charset="utf-8"><style>${STYLES}</style></head><body>${body}</body></html>`
}

/** `placement:<id>:ral` → the placement id; null for any other key. */
function placementIdFromRalKey(key: string): string | null {
  const match = /^placement:([^:]+):ral$/.exec(key)
  return match?.[1] ?? null
}

/**
 * Applies submitted values to the invoice and recomputes what it still
 * needs. `fields.<key>` values land in `fields` (keys the template does not
 * declare are ignored) and stay strings; a `placement:<id>:ral` value is
 * written into that placement's charge (amount and calculation, from the
 * charge's own percentage) and the total follows.
 */
export function applyFill(
  invoice: Invoice,
  template: InvoiceTemplate,
  configured: boolean,
  values: { key: string, value: string }[],
): Invoice {
  const now = new Date().toISOString()
  const fields: Record<string, string> = { ...invoice.fields }
  const declared = new Set(template.fields.map(field => field.key))
  let charges: InvoiceCharge[] = invoice.charges ?? []
  let filledPlacement = false
  for (const value of values) {
    if (value.key.startsWith('fields.')) {
      const key = value.key.slice('fields.'.length)
      if (!declared.has(key)) continue
      fields[key] = value.value
      continue
    }
    const placementId = placementIdFromRalKey(value.key)
    const ralCents = placementId === null ? null : moneyToCents(value.value)
    if (placementId === null || ralCents === null) continue
    const cents = ralCents
    charges = charges.map((charge) => {
      if (charge.source !== 'placement' || charge.placement_id !== placementId) return charge
      const percentage = charge.calculation?.percentage ?? '0.00'
      const amount = centsToMoney(feeCents(cents, percentage))
      filledPlacement = true
      return {
        ...charge,
        amount,
        calculation: {
          base: centsToMoney(cents),
          percentage,
          text: `RAL ${centsToMoney(cents)} × ${percentage}% = ${amount}`,
        },
        updated_at: now,
      }
    })
  }
  const filled: Invoice = {
    ...invoice,
    fields,
    charges,
    ...(filledPlacement ? { total: sumCharges(charges) } : {}),
    updated_at: now,
  }
  const missing = computeMissing(filled, template, configured)
  return { ...filled, missing, status: statusFor(missing) }
}
