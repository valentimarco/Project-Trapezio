import type { Delivery, Invoice, InvoiceStatus, InvoiceTemplate, MissingItem } from '~/types'

/**
 * Invoices built by `POST /invoices` — the mock's one exception to "nothing
 * is computed". These are pure functions: no msw import, no db, no events.
 * The handler decides the client, the rules and the template; everything
 * here turns them into the contract's `Invoice`, its `missing` items, its
 * status and a preview rendered with the client's template.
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

/** A full contract `Invoice` for a manual invoice: no lines, total 0.00, nothing sent yet. */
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
 * `invoice_field` item per required template field with no value yet.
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
  return missing
}

/** `blocked` while anything is missing, else `ready_for_review`. */
export function statusFor(missing: MissingItem[]): InvoiceStatus {
  return missing.length > 0 ? 'blocked' : 'ready_for_review'
}

/** The charges block: the lines as a table, or the empty marker. */
function chargesHtml(invoice: Invoice): string {
  const rows = invoice.charges ?? []
  if (rows.length === 0) return '<p><em>No lines</em></p>'
  const cells = rows
    .map(row => `<tr><td>${escapeHtml(row.description)}</td><td>${row.amount === null ? '—' : escapeHtml(euros(row.amount))}</td></tr>`)
    .join('')
  return `<table><tr><th>Description</th><th>Amount</th></tr>${cells}</table>`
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

/**
 * Applies submitted `fields.<key>` values to the invoice and recomputes
 * what it still needs. Values for keys the template does not declare are
 * ignored; every other value is kept a string.
 */
export function applyFill(
  invoice: Invoice,
  template: InvoiceTemplate,
  configured: boolean,
  values: { key: string, value: string }[],
): Invoice {
  const fields: Record<string, string> = { ...invoice.fields }
  const declared = new Set(template.fields.map(field => field.key))
  for (const value of values) {
    if (!value.key.startsWith('fields.')) continue
    const key = value.key.slice('fields.'.length)
    if (!declared.has(key)) continue
    fields[key] = value.value
  }
  const filled: Invoice = { ...invoice, fields, updated_at: new Date().toISOString() }
  const missing = computeMissing(filled, template, configured)
  return { ...filled, missing, status: statusFor(missing) }
}
