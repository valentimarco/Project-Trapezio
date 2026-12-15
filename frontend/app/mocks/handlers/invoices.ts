import { HttpResponse, http } from 'msw'
import type { HttpHandler } from 'msw'
import { mockEmit, notificationEvent, changedEvent } from '../bridge'
import { advance, saveDb } from '../db'
import type { MockDb, MockDeps } from '../db'
import { currentEpoch } from '../epoch'
import { fixtureInvoicePdf } from '../fixtures/invoicePdf'
import { CH_D3, INV_D } from '../fixtures/invoices'
import { applyFill, buildManualInvoice, buildPlacementCharge, buildSubscriptionCharge, computeMissing, kindFor, renderManualPreview, statusFor, sumCharges } from '../manualInvoice'
import type { PlacementLine } from '../manualInvoice'
import type { Invoice, InvoiceCharge, InvoiceTemplate, Placement } from '~/types'
import { corsHeaders, errorJson, intParam, preflight } from './passthrough'

/**
 * The invoice fakes — every path of `openapi.billing.yaml`'s invoice
 * surface. Nothing here computes a billing value: a mutation swaps in
 * one of the scenario's pre-written snapshots (`advance`), stores what
 * was submitted where the contract stores it (fields, notes, PO,
 * current_value, the paid flag), and emits the contract's events.
 *
 * The exception is an invoice built by `POST /invoices` (`created`): its
 * charges, total, kind, missing items, status and preview are derived from
 * the placements and the subscription it names, and change with them
 * through `POST`/`DELETE /invoices/{id}/placements` (see
 * `manualInvoice.ts`).
 *
 * The charges surface is deliberately scripted: only Delta's `POST` has
 * a next state (`afterChargeAdd`); every other charge mutation answers
 * `409 mock_not_scripted` instead of pretending to recalculate.
 */

function nowIso(): string {
  return new Date().toISOString()
}

/** The real API's page cap for the placements a create or an add names, and the safety cap for its pages. */
const REAL_PAGE = 200
const MAX_PLACEMENT_PAGES = 10

/** What the mock needs of a real subscription row. */
interface RealSubscription {
  id: string
  amount: string
  status: string
}

/** A field error of the contract's `422 validation_failed`. */
interface FieldErrorBody {
  field: string
  rule: string
  message: string
}

/**
 * The client's placements for the ids a request names, from the real API.
 * The real rows carry no names here, so each candidate is looked up with
 * `GET /candidates/{id}` (cached per call). Null when the real API could
 * not be read.
 */
async function loadPlacementLines(
  deps: MockDeps,
  request: Request,
  clientId: string,
  ids: Set<string>,
): Promise<Map<string, PlacementLine> | null> {
  const rows = new Map<string, Placement>()
  let offset = 0
  for (let page = 0; page < MAX_PLACEMENT_PAGES; page++) {
    const url = new URL('/placements', request.url)
    url.searchParams.set('client_id', clientId)
    url.searchParams.set('limit', String(REAL_PAGE))
    url.searchParams.set('offset', String(offset))
    let res: Response
    try {
      res = await deps.realFetch(new Request(url.toString()))
    } catch {
      return null
    }
    if (!res.ok) return null
    const body = await res.json() as { items?: Placement[], total?: number }
    const items = Array.isArray(body.items) ? body.items : []
    for (const row of items) {
      if (ids.has(row.id)) rows.set(row.id, row)
    }
    offset += items.length
    if (items.length === 0 || rows.size === ids.size || offset >= (body.total ?? offset)) break
  }

  const names = new Map<string, string>()
  for (const row of rows.values()) {
    if (names.has(row.candidate_id)) continue
    let name = row.candidate_id.slice(0, 8)
    try {
      const res = await deps.realFetch(new Request(new URL('/candidates/' + row.candidate_id, request.url)))
      if (res.ok) {
        const body = await res.json() as { first_name?: unknown, last_name?: unknown }
        const full = [body.first_name, body.last_name]
          .filter((part): part is string => typeof part === 'string' && part !== '')
          .join(' ')
        if (full !== '') name = full
      }
    } catch {
      // The line still renders with the short candidate id.
    }
    names.set(row.candidate_id, name)
  }

  const lines = new Map<string, PlacementLine>()
  for (const row of rows.values()) {
    lines.set(row.id, {
      id: row.id,
      candidate_name: names.get(row.candidate_id) ?? row.candidate_id.slice(0, 8),
      ral: row.ral,
      fee_percentage: row.fee_percentage,
    })
  }
  return lines
}

/** The client's first `active` subscription, or null (also when the real API could not be read). */
async function loadActiveSubscription(deps: MockDeps, request: Request, clientId: string): Promise<RealSubscription | null> {
  try {
    const url = new URL('/subscriptions', request.url)
    url.searchParams.set('client_id', clientId)
    url.searchParams.set('limit', '50')
    const res = await deps.realFetch(new Request(url.toString()))
    if (!res.ok) return null
    const body = await res.json() as { items?: RealSubscription[] }
    return (body.items ?? []).find(subscription => subscription.status === 'active') ?? null
  } catch {
    return null
  }
}

/** Every placement already on an invoice (any scenario's charges). */
function billedPlacementIds(db: MockDb): Set<string> {
  const ids = new Set<string>()
  for (const scenario of Object.values(db.scenarios)) {
    for (const charge of scenario.current.charges ?? []) {
      if (charge.placement_id) ids.add(charge.placement_id)
    }
  }
  return ids
}

/** The template an invoice renders with: its own, else the default one, else the first. */
function resolveTemplate(db: MockDb, templateId: string | null): InvoiceTemplate | undefined {
  return (templateId ? db.templates[templateId] : undefined)
    ?? Object.values(db.templates).find(template => template.is_default)
    ?? Object.values(db.templates)[0]
}

/** `YYYY-MM-DD` + days, plain UTC date math (the mock's contract dates are strings). */
function addDays(isoDate: string, days: number): string {
  const date = new Date(`${isoDate}T00:00:00Z`)
  date.setUTCDate(date.getUTCDate() + days)
  return date.toISOString().slice(0, 10)
}

/** The invoice's list shape: no `charges` on items (single-invoice responses carry them). */
function listShape(inv: Invoice): Omit<Invoice, 'charges'> {
  const { charges: _charges, ...rest } = inv
  return rest
}

/** Filters the scenario fixtures the way the contract's query parameters filter. */
function filterInvoices(all: Invoice[], url: URL): Invoice[] {
  let items = all
  const status = url.searchParams.get('status')
  if (status) items = items.filter(i => i.status === status)
  const overdue = url.searchParams.get('overdue')
  if (overdue === 'true' || overdue === 'false') items = items.filter(i => i.overdue === (overdue === 'true'))
  const hasMissing = url.searchParams.get('has_missing')
  if (hasMissing === 'true' || hasMissing === 'false') items = items.filter(i => (i.missing.length > 0) === (hasMissing === 'true'))
  const deliveryStatus = url.searchParams.get('delivery_status')
  if (deliveryStatus) items = items.filter(i => i.delivery.status === deliveryStatus)
  const clientId = url.searchParams.get('client_id')
  if (clientId) items = items.filter(i => i.client_id === clientId)
  const q = url.searchParams.get('q')
  if (q) {
    const needle = q.toLowerCase()
    items = items.filter(i => `${i.client_name} ${i.number ?? ''}`.toLowerCase().includes(needle))
  }
  return items
}

/** One fill value off the wire. */
interface FillValue {
  key?: unknown
  value?: unknown
}

export function createInvoiceHandlers(deps: MockDeps): HttpHandler[] {
  /**
   * Per-invoice send tokens: the delayed outcome only fires for the
   * send that scheduled it. Together with the captured db epoch and the
   * still-queued delivery check below, a "Reset mock data" mid-send can
   * never flip the freshly re-seeded invoice: the stale timer's epoch is
   * gone, its token was superseded (or its delivery is no longer
   * queued), and it no-ops.
   */
  const sendTokens = new Map<string, number>()
  let sendTokenSeq = 0

  /** Emits `changed {invoices, ids}` + `changed {dashboard}` — the fill/mark/patch announce set. */
  function emitInvoiceChanged(id: string, dashboard = true): void {
    mockEmit(changedEvent('invoices', [id]))
    if (dashboard) mockEmit(changedEvent('dashboard'))
  }

  /**
   * Rebuilds a created invoice after its candidates changed: the total,
   * the kind, the missing items, the status and the preview all follow the
   * charges. Null when the invoice has no template to render with.
   */
  function applyChargeChange(db: MockDb, id: string, charges: InvoiceCharge[]): Invoice | null {
    const scenario = db.scenarios[id]
    if (!scenario) return null
    const template = resolveTemplate(db, scenario.current.template_id)
    if (!template) return null
    const invoice: Invoice = {
      ...scenario.current,
      charges,
      total: sumCharges(charges),
      kind: kindFor(charges),
      updated_at: nowIso(),
    }
    const configured = db.rules[invoice.client_id]?.configured ?? false
    const missing = computeMissing(invoice, template, configured)
    const next: Invoice = { ...invoice, missing, status: statusFor(missing) }
    scenario.current = next
    scenario.previewHtml = renderManualPreview({ invoice: next, template, agencyName: db.settings.agency_name ?? 'Agency' })
    return next
  }

  /** The delayed send transition: swap the outcome snapshot, then notify. No-ops unless this exact send is still pending in the same db epoch. */
  function finishSend(id: string, token: number, epoch: number): void {
    if (currentEpoch() !== epoch) return // a reset since this send: the fresh scenario is not ours to touch
    if (sendTokens.get(id) !== token) return // a different send superseded this one
    const db = deps.db()
    const scenario = db.scenarios[id]
    if (!scenario) return // deleted while queued
    if (scenario.current.delivery.status !== 'queued') return // something already resolved this delivery
    if (scenario.created) {
      // A manual invoice: the delivery succeeds and the job assigns its own M- number.
      const now = nowIso()
      const issuedCount = Object.values(db.scenarios).filter(s => s.created && s.current.number !== null).length
      const issued: Invoice = {
        ...scenario.current,
        status: 'issued',
        number: `M-${String(issuedCount + 1).padStart(4, '0')}`,
        issued_at: now,
        due_date: addDays(now.slice(0, 10), 30),
        delivery: {
          ...scenario.current.delivery,
          status: 'sent',
          sent_at: now,
          error: null,
        },
        updated_at: now,
      }
      scenario.current = issued
      const template = resolveTemplate(db, issued.template_id)
      if (template) scenario.previewHtml = renderManualPreview({ invoice: issued, template, agencyName: db.settings.agency_name ?? 'Agency' })
      saveDb(db)
      mockEmit(notificationEvent('invoice_sent', `Invoice ${issued.number} sent to ${issued.delivery.to}`, {
        invoice_id: id,
        client_id: issued.client_id,
        client_name: issued.client_name,
        number: issued.number,
        error: null,
      }))
      emitInvoiceChanged(id)
      return
    }
    const failed = scenario.sendOutcome === 'fail'
    const after = advance(db, id, failed ? 'afterSendFailed' : 'afterSend')
    if (!after) return
    saveDb(db)
    if (failed) {
      mockEmit(notificationEvent('invoice_send_failed', `Invoice to ${after.client_name} could not be sent`, {
        invoice_id: id,
        client_id: after.client_id,
        client_name: after.client_name,
        number: null,
        error: after.delivery.error ?? 'Delivery failed',
      }))
    } else {
      mockEmit(notificationEvent('invoice_sent', `Invoice ${after.number} sent to ${after.delivery.to}`, {
        invoice_id: id,
        client_id: after.client_id,
        client_name: after.client_name,
        number: after.number,
        error: null,
      }))
    }
    emitInvoiceChanged(id)
  }

  return [
    // -------------------------------------------------------------- the list
    http.get('*/invoices', ({ request }) => {
      const db = deps.db()
      const url = new URL(request.url)
      const all = Object.values(db.scenarios).map(s => s.current)
      // Open invoices first, then the rest — each group keeps the fixed fixture order.
      const open = all.filter(i => i.status === 'blocked' || i.status === 'ready_for_review')
      const rest = all.filter(i => i.status !== 'blocked' && i.status !== 'ready_for_review')
      const items = filterInvoices([...open, ...rest], url)
      const limit = intParam(url, 'limit', 50)
      const offset = intParam(url, 'offset', 0)
      return HttpResponse.json({ items: items.slice(offset, offset + limit).map(listShape), total: items.length }, { headers: corsHeaders(request) })
    }),

    // --------------------------------------------------------- create by hand
    // An invoice for a client, billed from the placements it names and,
    // optionally, the client's active subscription. Its charges, total,
    // kind, missing items, status and preview are derived from them (the
    // one computed case).
    http.post('*/invoices', async ({ request }) => {
      const db = deps.db()
      const input = await request.json() as {
        client_id?: unknown
        billing_date?: unknown
        placement_ids?: unknown
        include_subscription?: unknown
      }
      const errors: FieldErrorBody[] = []
      if (typeof input?.client_id !== 'string' || input.client_id === '') {
        errors.push({ field: 'client_id', rule: 'required', message: 'A client is required' })
      }
      if (input?.billing_date !== undefined && input.billing_date !== null
        && (typeof input.billing_date !== 'string' || !/^\d{4}-\d{2}-\d{2}$/.test(input.billing_date))) {
        errors.push({ field: 'billing_date', rule: 'format', message: 'billing_date must be a YYYY-MM-DD date' })
      }
      let placementIds: string[] = []
      if (input?.placement_ids !== undefined) {
        if (!Array.isArray(input.placement_ids) || !input.placement_ids.every(id => typeof id === 'string' && id !== '')) {
          errors.push({ field: 'placement_ids', rule: 'format', message: 'placement_ids must be a list of placement ids' })
        } else {
          placementIds = [...new Set(input.placement_ids as string[])]
        }
      }
      if (input?.include_subscription !== undefined && typeof input.include_subscription !== 'boolean') {
        errors.push({ field: 'include_subscription', rule: 'format', message: 'include_subscription must be true or false' })
      }
      if (errors.length > 0) return errorJson(request, 422, 'validation_failed', 'Invalid invoice', errors)

      const clientId = input.client_id as string
      const billingDate = typeof input.billing_date === 'string' ? input.billing_date : null
      const includeSubscription = input.include_subscription === true

      // A fixture client is in the db; a real one is looked up through the real API.
      let clientName: string | undefined = db.clients[clientId]?.name
      if (!clientName) {
        let res: Response
        try {
          res = await deps.realFetch(new Request(new URL('/clients/' + clientId, request.url)))
        } catch {
          return errorJson(request, 404, 'not_found', 'Client not found')
        }
        if (!res.ok) return errorJson(request, 404, 'not_found', 'Client not found')
        const body = await res.json() as { name?: unknown }
        clientName = typeof body.name === 'string' ? body.name : undefined
      }
      if (!clientName) return errorJson(request, 404, 'not_found', 'Client not found')

      const rules = db.rules[clientId]
      const configured = rules?.configured ?? false
      const template = resolveTemplate(db, rules?.template_id ?? null)
      if (!template) return errorJson(request, 422, 'validation_failed', 'No invoice template is available')

      // The candidates: placements of this client that no invoice bills yet.
      const lines = placementIds.length > 0
        ? await loadPlacementLines(deps, request, clientId, new Set(placementIds))
        : new Map<string, PlacementLine>()
      if (lines === null) {
        return errorJson(request, 422, 'validation_failed', 'Invalid invoice', [{
          field: 'placement_ids',
          rule: 'invalid_reference',
          message: 'The client placements could not be loaded',
        }])
      }
      const billed = billedPlacementIds(db)
      const placementErrors = placementIds.flatMap((placementId): FieldErrorBody[] => {
        if (billed.has(placementId)) {
          return [{ field: 'placement_ids', rule: 'duplicate', message: `Placement ${placementId} is already on an invoice` }]
        }
        if (!lines.has(placementId)) {
          return [{ field: 'placement_ids', rule: 'invalid_reference', message: `Placement ${placementId} is not a placement of this client` }]
        }
        return []
      })
      if (placementErrors.length > 0) return errorJson(request, 422, 'validation_failed', 'Invalid invoice', placementErrors)

      // The optional monthly subscription: the client's first active one.
      const subscription = includeSubscription ? await loadActiveSubscription(deps, request, clientId) : null
      if (includeSubscription && subscription === null) {
        return errorJson(request, 422, 'validation_failed', 'Invalid invoice', [{
          field: 'include_subscription',
          rule: 'not_found',
          message: 'The client has no active subscription',
        }])
      }

      const invoice = buildManualInvoice({ clientId, clientName, billingDate, templateId: template.id, configured })
      const now = nowIso()
      const charges: InvoiceCharge[] = [
        ...placementIds
          .map(placementId => lines.get(placementId))
          .filter((line): line is PlacementLine => line !== undefined)
          .map(line => buildPlacementCharge({ invoiceId: invoice.id, placement: line, now })),
        ...(subscription !== null ? [buildSubscriptionCharge({ invoiceId: invoice.id, subscription, now })] : []),
      ]
      invoice.charges = charges
      invoice.total = sumCharges(charges)
      invoice.kind = kindFor(charges)
      const missing = computeMissing(invoice, template, configured)
      invoice.missing = missing
      invoice.status = statusFor(missing)
      const previewHtml = renderManualPreview({ invoice, template, agencyName: db.settings.agency_name ?? 'Agency' })
      db.scenarios[invoice.id] = { current: invoice, next: {}, created: true, previewHtml }
      saveDb(db)
      emitInvoiceChanged(invoice.id)
      return HttpResponse.json(invoice, { status: 201, headers: corsHeaders(request) })
    }),

    // ------------------------------------------------- candidates on the bill
    // A created invoice's candidates can change until it is sent: add more
    // of the client's placements, or drop one (its charge goes with it).
    // Only a `created` invoice knows how to rebuild itself; everything
    // else says so instead of pretending to recalculate. These two sit
    // before the `/invoices/{id}` handlers so no broader path can shadow them.
    http.post('*/invoices/:id/placements', async ({ request, params }) => {
      const db = deps.db()
      const id = String(params.id ?? '')
      const scenario = db.scenarios[id]
      if (!scenario) return errorJson(request, 404, 'not_found', 'Invoice not found')
      if (!scenario.created) return errorJson(request, 409, 'mock_not_scripted', 'Not scripted in the mock')
      const current = scenario.current
      if (current.status !== 'blocked' && current.status !== 'ready_for_review') {
        return errorJson(request, 409, 'wrong_state', 'Only a blocked or ready-for-review invoice can add candidates', { status: current.status })
      }
      const input = await request.json() as { placement_ids?: unknown }
      if (!Array.isArray(input?.placement_ids) || input.placement_ids.length === 0
        || !input.placement_ids.every(value => typeof value === 'string' && value !== '')) {
        return errorJson(request, 422, 'validation_failed', 'Invalid placements', [{
          field: 'placement_ids',
          rule: 'required',
          message: 'At least one placement is required',
        }])
      }
      const placementIds = [...new Set(input.placement_ids as string[])]
      const lines = await loadPlacementLines(deps, request, current.client_id, new Set(placementIds))
      if (lines === null) {
        return errorJson(request, 422, 'validation_failed', 'Invalid placements', [{
          field: 'placement_ids',
          rule: 'invalid_reference',
          message: 'The client placements could not be loaded',
        }])
      }
      const billed = billedPlacementIds(db)
      const placementErrors = placementIds.flatMap((placementId): FieldErrorBody[] => {
        if (billed.has(placementId)) {
          return [{ field: 'placement_ids', rule: 'duplicate', message: `Placement ${placementId} is already on an invoice` }]
        }
        if (!lines.has(placementId)) {
          return [{ field: 'placement_ids', rule: 'invalid_reference', message: `Placement ${placementId} is not a placement of this client` }]
        }
        return []
      })
      if (placementErrors.length > 0) return errorJson(request, 422, 'validation_failed', 'Invalid placements', placementErrors)

      const now = nowIso()
      const added = placementIds
        .map(placementId => lines.get(placementId))
        .filter((line): line is PlacementLine => line !== undefined)
        .map(line => buildPlacementCharge({ invoiceId: id, placement: line, now }))
      const updated = applyChargeChange(db, id, [...(current.charges ?? []), ...added])
      if (!updated) return errorJson(request, 422, 'validation_failed', 'No invoice template is available')
      saveDb(db)
      emitInvoiceChanged(id)
      return HttpResponse.json(updated, { headers: corsHeaders(request) })
    }),

    http.delete('*/invoices/:id/placements/:placementId', ({ request, params }) => {
      const db = deps.db()
      const id = String(params.id ?? '')
      const scenario = db.scenarios[id]
      if (!scenario) return errorJson(request, 404, 'not_found', 'Invoice not found')
      if (!scenario.created) return errorJson(request, 409, 'mock_not_scripted', 'Not scripted in the mock')
      const current = scenario.current
      if (current.status !== 'blocked' && current.status !== 'ready_for_review') {
        return errorJson(request, 409, 'wrong_state', 'Only a blocked or ready-for-review invoice can change its candidates', { status: current.status })
      }
      const placementId = String(params.placementId ?? '')
      const charges = current.charges ?? []
      if (!charges.some(charge => charge.placement_id === placementId)) {
        return errorJson(request, 404, 'not_found', 'The placement is not on this invoice')
      }
      const updated = applyChargeChange(db, id, charges.filter(charge => charge.placement_id !== placementId))
      if (!updated) return errorJson(request, 422, 'validation_failed', 'No invoice template is available')
      saveDb(db)
      emitInvoiceChanged(id)
      return HttpResponse.json(updated, { headers: corsHeaders(request) })
    }),

    // ------------------------------------------------------------- the item
    http.get('*/invoices/:id', ({ request, params }) => {
      const db = deps.db()
      const scenario = db.scenarios[String(params.id ?? '')]
      if (!scenario) return errorJson(request, 404, 'not_found', 'Invoice not found')
      return HttpResponse.json(scenario.current, { headers: corsHeaders(request) })
    }),

    // PATCH (notes / PO): copy the submitted strings and the audit reason.
    http.patch('*/invoices/:id', async ({ request, params }) => {
      const db = deps.db()
      const scenario = db.scenarios[String(params.id ?? '')]
      if (!scenario) return errorJson(request, 404, 'not_found', 'Invoice not found')
      const input = await request.json() as { notes?: unknown; po_number?: unknown; audit_reason?: unknown }
      if (typeof input?.audit_reason !== 'string' || input.audit_reason === '') {
        return errorJson(request, 422, 'validation_failed', 'Invalid invoice', [{ field: 'audit_reason', rule: 'required', message: 'An audit reason is required' }])
      }
      scenario.current = {
        ...scenario.current,
        ...(input.notes !== undefined ? { notes: input.notes as string | null } : {}),
        ...(input.po_number !== undefined ? { po_number: input.po_number as string | null } : {}),
        audit_reason: input.audit_reason,
        updated_at: nowIso(),
      }
      saveDb(db)
      emitInvoiceChanged(scenario.current.id, false)
      return HttpResponse.json(scenario.current, { headers: corsHeaders(request) })
    }),

    // DELETE: only what was never issued; the scenario is removed.
    http.delete('*/invoices/:id', ({ request, params }) => {
      const db = deps.db()
      const id = String(params.id ?? '')
      const scenario = db.scenarios[id]
      if (!scenario) return errorJson(request, 404, 'not_found', 'Invoice not found')
      if (scenario.current.status !== 'blocked' && scenario.current.status !== 'ready_for_review') {
        return errorJson(request, 409, 'wrong_state', 'Only a blocked or ready-for-review invoice can be deleted', { status: scenario.current.status })
      }
      delete db.scenarios[id]
      saveDb(db)
      mockEmit(changedEvent('invoices'))
      mockEmit(changedEvent('dashboard'))
      return new HttpResponse(null, { status: 204, headers: corsHeaders(request) })
    }),

    // ---------------------------------------------------------------- fill
    http.post('*/invoices/:id/fill', async ({ request, params }) => {
      const db = deps.db()
      const id = String(params.id ?? '')
      const scenario = db.scenarios[id]
      if (!scenario) return errorJson(request, 404, 'not_found', 'Invoice not found')
      const current = scenario.current
      if (current.status !== 'blocked' && current.status !== 'ready_for_review') {
        return errorJson(request, 409, 'wrong_state', 'Only a blocked or ready-for-review invoice can be filled', { status: current.status })
      }
      const body = await request.json() as { values?: unknown }
      const values = Array.isArray(body?.values) ? (body.values as FillValue[]) : []
      if (values.length === 0 || !values.every(v => typeof v?.key === 'string' && typeof v?.value === 'string')) {
        return errorJson(request, 422, 'validation_failed', 'Invalid fill', [{ field: 'values', rule: 'required', message: 'Each value needs a key and a value' }])
      }

      // Every submitted key must name a missing item of this invoice.
      const items: typeof current.missing = []
      for (const v of values) {
        const item = current.missing.find(m => m.key === v.key)
        if (!item) {
          return errorJson(request, 422, 'validation_failed', 'Unknown missing item', [{ field: v.key, rule: 'unknown', message: 'Not a missing item of this invoice' }])
        }
        if (item.kind === 'client_setup') {
          return errorJson(request, 422, 'validation_failed', 'Not fillable here', [{ field: v.key, rule: 'not_fillable', message: 'This item is fixed on the client, not on the invoice' }])
        }
        items.push(item)
      }

      // A hand-built invoice has no scripted snapshot: the values are merged
      // and what it still needs is recomputed from its template.
      if (scenario.created) {
        const template = resolveTemplate(db, current.template_id)
        if (!template) return errorJson(request, 422, 'validation_failed', 'No invoice template is available')
        const configured = db.rules[current.client_id]?.configured ?? false
        const filled = applyFill(current, template, configured, values.map(v => ({ key: v.key as string, value: v.value as string })))
        scenario.current = filled
        scenario.previewHtml = renderManualPreview({ invoice: filled, template, agencyName: db.settings.agency_name ?? 'Agency' })
        saveDb(db)
        emitInvoiceChanged(id)
        return HttpResponse.json(filled, { headers: corsHeaders(request) })
      }

      // Complete when the submitted keys cover every fillable item.
      const fillable = current.missing.filter(m => m.input !== null)
      const complete = fillable.every(m => values.some(v => v.key === m.key))
      if (complete) {
        const next = advance(db, id, 'afterFill')
        if (!next) return errorJson(request, 422, 'validation_failed', 'This fill has no scripted next state')
        for (const v of values) {
          if (typeof v.key === 'string' && v.key.startsWith('fields.')) next.fields[v.key.slice('fields.'.length)] = v.value as string
        }
        saveDb(db)
        emitInvoiceChanged(id)
        return HttpResponse.json(next, { headers: corsHeaders(request) })
      }

      // Partial: the values are recorded on the matching items; the status does not change.
      for (const item of items) item.current_value = values.find(v => v.key === item.key)!.value as string
      saveDb(db)
      emitInvoiceChanged(id)
      return HttpResponse.json(current, { headers: corsHeaders(request) })
    }),

    // ------------------------------------------------------------- charges
    // Only Delta's POST is scripted; everything else says so.
    http.post('*/invoices/:id/charges', async ({ request, params }) => {
      const db = deps.db()
      const id = String(params.id ?? '')
      const scenario = db.scenarios[id]
      if (!scenario) return errorJson(request, 404, 'not_found', 'Invoice not found')
      if (id !== INV_D) return errorJson(request, 409, 'mock_not_scripted', 'Not scripted in the mock')
      const input = await request.json() as { description?: unknown; amount?: unknown; audit_reason?: unknown }
      if (typeof input?.description !== 'string' || input.description === '' || typeof input?.audit_reason !== 'string' || input.audit_reason === '' || (typeof input?.amount !== 'string' && typeof input?.amount !== 'number')) {
        return errorJson(request, 422, 'validation_failed', 'Invalid charge', [
          ...(typeof input?.description !== 'string' || input.description === '' ? [{ field: 'description', rule: 'required', message: 'A description is required' }] : []),
          ...(typeof input?.amount !== 'string' && typeof input?.amount !== 'number' ? [{ field: 'amount', rule: 'required', message: 'An amount is required' }] : []),
          ...(typeof input?.audit_reason !== 'string' || input.audit_reason === '' ? [{ field: 'audit_reason', rule: 'required', message: 'An audit reason is required' }] : []),
        ])
      }
      const next = advance(db, id, 'afterChargeAdd')
      if (!next) return errorJson(request, 409, 'mock_not_scripted', 'Not scripted in the mock')
      // The submitted description/audit reason land on the new manual line; the amount and the total stay pre-written.
      const line = next.charges?.find((c: InvoiceCharge) => c.id === CH_D3)
      if (line) {
        line.description = input.description as string
        line.audit_reason = input.audit_reason as string
      }
      saveDb(db)
      emitInvoiceChanged(id, false)
      return HttpResponse.json(next, { status: 201, headers: corsHeaders(request) })
    }),

    http.put('*/invoices/:id/charges/:chargeId', ({ request, params }) => {
      const db = deps.db()
      if (!db.scenarios[String(params.id ?? '')]) return errorJson(request, 404, 'not_found', 'Invoice not found')
      return errorJson(request, 409, 'mock_not_scripted', 'Not scripted in the mock')
    }),
    http.delete('*/invoices/:id/charges/:chargeId', ({ request, params }) => {
      const db = deps.db()
      if (!db.scenarios[String(params.id ?? '')]) return errorJson(request, 404, 'not_found', 'Invoice not found')
      return errorJson(request, 409, 'mock_not_scripted', 'Not scripted in the mock')
    }),
    http.post('*/invoices/:id/charges/:chargeId/reset', ({ request, params }) => {
      const db = deps.db()
      if (!db.scenarios[String(params.id ?? '')]) return errorJson(request, 404, 'not_found', 'Invoice not found')
      return errorJson(request, 409, 'mock_not_scripted', 'Not scripted in the mock')
    }),

    // ---------------------------------------------------------------- send
    http.post('*/invoices/:id/send', ({ request, params }) => {
      const db = deps.db()
      const id = String(params.id ?? '')
      const scenario = db.scenarios[id]
      if (!scenario) return errorJson(request, 404, 'not_found', 'Invoice not found')
      const current = scenario.current
      if (current.status !== 'ready_for_review') {
        return errorJson(request, 409, 'wrong_state', 'Only a ready-for-review invoice can be sent', { status: current.status })
      }
      if (!db.settings.agency_email) {
        return errorJson(request, 422, 'validation_failed', 'The agency email is not set', ['agency_email_missing'])
      }
      if (current.delivery.status === 'queued') {
        return errorJson(request, 409, 'send_in_progress', 'A delivery is already queued')
      }
      if (scenario.created) {
        // A manual invoice: queue the delivery; the timer below issues it with
        // its own M- number (no pre-written snapshot, no send outcome).
        const queued: Invoice = {
          ...current,
          delivery: { status: 'queued', to: db.settings.agency_email, cc: [], attempted_at: nowIso(), sent_at: null, error: null },
          updated_at: nowIso(),
        }
        scenario.current = queued
        saveDb(db)
        const token = ++sendTokenSeq
        sendTokens.set(id, token)
        const epoch = currentEpoch()
        setTimeout(() => finishSend(id, token, epoch), 1500)
        return HttpResponse.json(queued, { status: 202, headers: corsHeaders(request) })
      }
      const next = advance(db, id, 'afterSendQueued')
      if (!next) return errorJson(request, 422, 'validation_failed', 'This send has no scripted next state')
      saveDb(db)
      // The delivery job: 1.5 s later the pre-written outcome lands (the
      // ruling's plain setTimeout, so tests drive it with fake timers).
      // The token + epoch pair identifies THIS send; a reset in between
      // makes the timer no-op (see finishSend).
      const token = ++sendTokenSeq
      sendTokens.set(id, token)
      const epoch = currentEpoch()
      setTimeout(() => finishSend(id, token, epoch), 1500)
      return HttpResponse.json(next, { status: 202, headers: corsHeaders(request) })
    }),

    // ------------------------------------------------------- the paid flag
    http.post('*/invoices/:id/mark-paid', async ({ request, params }) => {
      const db = deps.db()
      const scenario = db.scenarios[String(params.id ?? '')]
      if (!scenario) return errorJson(request, 404, 'not_found', 'Invoice not found')
      if (scenario.current.status !== 'issued') {
        return errorJson(request, 409, 'wrong_state', 'Only an issued invoice can be marked paid', { status: scenario.current.status })
      }
      const input = await request.json() as { paid_at?: unknown }
      if (typeof input?.paid_at !== 'string' || !/^\d{4}-\d{2}-\d{2}$/.test(input.paid_at)) {
        return errorJson(request, 422, 'validation_failed', 'Invalid paid_at', [{ field: 'paid_at', rule: 'format', message: 'paid_at must be a YYYY-MM-DD date' }])
      }
      // A user-set flag, not a calculation: status, the submitted date, overdue false.
      scenario.current = { ...scenario.current, status: 'paid', paid_at: input.paid_at, overdue: false, updated_at: nowIso() }
      saveDb(db)
      emitInvoiceChanged(scenario.current.id)
      return HttpResponse.json(scenario.current, { headers: corsHeaders(request) })
    }),

    http.post('*/invoices/:id/mark-unpaid', ({ request, params }) => {
      const db = deps.db()
      const scenario = db.scenarios[String(params.id ?? '')]
      if (!scenario) return errorJson(request, 404, 'not_found', 'Invoice not found')
      if (scenario.current.status !== 'paid') {
        return errorJson(request, 409, 'wrong_state', 'Only a paid invoice can be marked unpaid', { status: scenario.current.status })
      }
      scenario.current = { ...scenario.current, status: 'issued', paid_at: null, updated_at: nowIso() }
      saveDb(db)
      emitInvoiceChanged(scenario.current.id)
      return HttpResponse.json(scenario.current, { headers: corsHeaders(request) })
    }),

    // ------------------------------------------------------- preview / pdf
    http.get('*/invoices/:id/preview', ({ request, params }) => {
      const db = deps.db()
      const scenario = db.scenarios[String(params.id ?? '')]
      if (!scenario) return errorJson(request, 404, 'not_found', 'Invoice not found')
      if (!scenario.previewHtml) return errorJson(request, 404, 'not_found', 'No preview scripted for this invoice')
      return new HttpResponse(scenario.previewHtml, { status: 200, headers: { 'content-type': 'text/html; charset=utf-8', ...corsHeaders(request) } })
    }),

    // The file that is (or was) sent: the committed static mock PDF.
    http.get('*/invoices/:id/pdf', ({ request, params }) => {
      const db = deps.db()
      if (!db.scenarios[String(params.id ?? '')]) return errorJson(request, 404, 'not_found', 'Invoice not found')
      return new HttpResponse(fixtureInvoicePdf, { status: 200, headers: { 'content-type': 'application/pdf', ...corsHeaders(request) } })
    }),

    // ------------------------------------------------------------ preflight
    http.options('*/invoices', ({ request }) => preflight(request)),
    http.options('*/invoices/:id', ({ request }) => preflight(request)),
    http.options('*/invoices/:id/fill', ({ request }) => preflight(request)),
    http.options('*/invoices/:id/charges', ({ request }) => preflight(request)),
    http.options('*/invoices/:id/charges/:chargeId', ({ request }) => preflight(request)),
    http.options('*/invoices/:id/charges/:chargeId/reset', ({ request }) => preflight(request)),
    http.options('*/invoices/:id/placements', ({ request }) => preflight(request)),
    http.options('*/invoices/:id/placements/:placementId', ({ request }) => preflight(request)),
    http.options('*/invoices/:id/send', ({ request }) => preflight(request)),
    http.options('*/invoices/:id/mark-paid', ({ request }) => preflight(request)),
    http.options('*/invoices/:id/mark-unpaid', ({ request }) => preflight(request)),
    http.options('*/invoices/:id/preview', ({ request }) => preflight(request)),
    http.options('*/invoices/:id/pdf', ({ request }) => preflight(request)),
  ]
}
