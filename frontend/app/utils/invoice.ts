import type { Invoice, InvoiceCharge, MissingItem, RuleCheck, Settings } from '~/types'
import { normalizeDecimalInput } from '~/utils/format'
import { normalizeAttribute } from '~/utils/matches'

type ChargeInput = import('~/types/billing').components['schemas']['ChargeInput']
type InvoicePatch = import('~/types/api').components['schemas']['InvoicePatch']

/**
 * The invoice editor's pure helpers. Nothing here calculates a billing
 * value: the functions choose which lifecycle actions the backend's status
 * allows, validate what a person typed into the contract's exact request
 * bodies (money and percent stay strings) and build the confirmation copy.
 */

export type MissingInputKind = 'text' | 'money' | 'percent' | 'date' | 'email' | 'int' | 'none'

export interface InvoiceActionState {
  send: boolean
  sendReason?: string
  sendLabel: 'Send' | 'Retry send'
  markPaid: boolean
  markUnpaid: boolean
  delete: boolean
  editLines: boolean
  fill: boolean
}

/**
 * What the editor may offer for this invoice, from the backend's own
 * `status`, `delivery.status` and `overdue` values. The frontend never
 * derives a state: `blocked ↔ ready_for_review` and `issued → paid` are
 * the server's lifecycle, and `overdue` simply rides along.
 */
export function invoiceActions(inv: Invoice): InvoiceActionState {
  const open = inv.status === 'blocked' || inv.status === 'ready_for_review'
  const delivery = inv.delivery
  const queued = delivery?.status === 'queued'
  const failed = inv.status === 'ready_for_review' && delivery?.status === 'failed'

  let send = false
  let sendReason: string | undefined
  if (inv.status === 'blocked') {
    sendReason = 'Fill what is missing first'
  } else if (queued) {
    sendReason = 'Sending…'
  } else if (inv.status === 'ready_for_review') {
    send = true
  } else {
    sendReason = 'Only a ready invoice can be sent'
  }

  const state: InvoiceActionState = {
    send,
    sendLabel: failed ? 'Retry send' : 'Send',
    markPaid: inv.status === 'issued',
    markUnpaid: inv.status === 'paid',
    delete: open,
    editLines: open,
    fill: open,
  }
  if (sendReason !== undefined) state.sendReason = sendReason
  return state
}

/** How often the editor re-asks for a queued invoice as a safety net for lost SSE events. */
export const INVOICE_POLL_INTERVAL_MS = 2000

/** The safety poll stops after five minutes instead of spinning forever. */
export const INVOICE_POLL_MAX_MS = 5 * 60 * 1000

/** Whether the loaded invoice's delivery is still queued (poll until it is not). */
export function shouldPollInvoice(
  invoice: Pick<Invoice, 'delivery'> | null | undefined,
): boolean {
  return invoice?.delivery?.status === 'queued'
}

/** Whether the queued-send safety poll has reached its five-minute cap. */
export function pollExpired(startMs: number, nowMs: number): boolean {
  return nowMs - startMs >= INVOICE_POLL_MAX_MS
}

/** A rule check's icon and the backend's message, rendered verbatim. */
export function ruleCheckLine(check: RuleCheck): { icon: 'check' | 'x'; text: string } {
  return {
    icon: check.passed ? 'check' : 'x',
    text: check.message,
  }
}

/**
 * The line modal's starting form. Description and amount are prefilled for
 * an edit (amount stays the backend string or empty while missing), but the
 * audit reason ALWAYS starts blank: every add or edit needs a new reason.
 */
export function chargeFormSeed(line?: InvoiceCharge | null): {
  description: string
  amount: string
  audit_reason: string
} {
  return {
    description: line?.description ?? '',
    amount: line?.amount ?? '',
    audit_reason: '',
  }
}

/** `client:<id>:rules` and `client:<id>:template` → the client id. */
export function clientIdFromKey(key: string): string | undefined {
  const match = /^client:([^:]+):(?:rules|template)$/.exec(key)
  return match?.[1]
}

/** The input a missing item asks for; `client_setup` (or no input) is not fillable here. */
export function missingInputKind(item: MissingItem): MissingInputKind {
  if (item.kind === 'client_setup' || item.input === null || item.input === undefined) return 'none'
  switch (item.input) {
    case 'text':
    case 'money':
    case 'percent':
    case 'date':
    case 'email':
    case 'int':
      return item.input
    default:
      return 'text'
  }
}

function normalizeWholeNumber(raw: string): string | null {
  const text = raw.trim()
  if (!/^-?\d+$/.test(text)) return null
  const negative = text.startsWith('-')
  const digits = (negative ? text.slice(1) : text).replace(/^0+(?=\d)/, '')
  return `${negative && digits !== '0' ? '-' : ''}${digits}`
}

/**
 * `POST /invoices/{id}/fill`'s body from the missing items and the raw form
 * values. Only items present in `items` are read; `client_setup`, input-less
 * items, unknown keys and blank values are skipped. Every invalid field is
 * reported together so the form can mark them all in one pass.
 */
export function fillPayload(
  items: MissingItem[],
  values: Record<string, string>,
): { values: { key: string; value: string }[] } | { errors: Record<string, string> } {
  const out: { key: string; value: string }[] = []
  const errors: Record<string, string> = {}

  for (const item of items) {
    const kind = missingInputKind(item)
    if (kind === 'none') continue
    const raw = values[item.key]
    if (typeof raw !== 'string' || raw.trim() === '') continue

    switch (kind) {
      case 'money': {
        const normalized = normalizeDecimalInput(raw)
        if (normalized === null) errors[item.key] = 'Not a valid amount'
        else out.push({ key: item.key, value: normalized })
        break
      }
      case 'percent': {
        const result = normalizeAttribute({
          key: item.key,
          label: item.label,
          input: 'percent',
          required: false,
        }, raw)
        if (result.error) errors[item.key] = result.error
        else if (typeof result.value === 'string') out.push({ key: item.key, value: result.value })
        break
      }
      case 'date': {
        const result = normalizeAttribute({
          key: item.key,
          label: item.label,
          input: 'date',
          required: false,
        }, raw)
        if (result.error) errors[item.key] = result.error
        else if (typeof result.value === 'string') out.push({ key: item.key, value: result.value })
        break
      }
      case 'email': {
        const result = normalizeAttribute({
          key: item.key,
          label: item.label,
          input: 'email',
          required: false,
        }, raw)
        if (result.error) errors[item.key] = result.error
        else if (typeof result.value === 'string') out.push({ key: item.key, value: result.value })
        break
      }
      case 'int': {
        const normalized = normalizeWholeNumber(raw)
        if (normalized === null) errors[item.key] = 'Not a valid whole number'
        else out.push({ key: item.key, value: normalized })
        break
      }
      case 'text': {
        out.push({ key: item.key, value: raw.trim() })
        break
      }
    }
  }

  if (Object.keys(errors).length > 0) return { errors }
  return { values: out }
}

/** The manual-line editor's form → the contract's exact `ChargeInput`. */
export function chargeInput(form: {
  description: string
  amount: string
  audit_reason: string
}): { value?: ChargeInput; errors?: Record<string, string> } {
  const errors: Record<string, string> = {}

  const description = form.description.trim()
  if (description === '') errors.description = 'A description is required'
  else if (description.length > 500) errors.description = 'At most 500 characters'

  const amount = normalizeDecimalInput(form.amount)
  if (amount === null || amount.startsWith('-')) errors.amount = 'Not a valid amount'

  const reason = form.audit_reason.trim()
  if (reason === '') errors.audit_reason = 'A reason is required'
  else if (reason.length > 1000) errors.audit_reason = 'At most 1000 characters'

  if (Object.keys(errors).length > 0) return { errors }
  return {
    value: {
      description,
      amount: amount as string,
      audit_reason: reason,
    },
  }
}

/**
 * `PATCH /invoices/{id}`'s body from the notes & PO form. `notes` and
 * `po_number` are included only when they differ from the server's current
 * values (`""` clears a set field, as the contract defines); a change with
 * no difference at all is refused locally as "Nothing to save".
 */
export function patchInput(
  form: { notes: string; po_number: string; audit_reason: string },
  original: { notes: string | null; po_number: string | null },
): { value?: InvoicePatch; errors?: Record<string, string> } {
  const errors: Record<string, string> = {}

  const reason = form.audit_reason.trim()
  if (reason === '') errors.audit_reason = 'A reason is required'
  else if (reason.length > 1000) errors.audit_reason = 'At most 1000 characters'

  const notes = form.notes.trim()
  const po = form.po_number.trim()
  const originalNotes = original.notes ?? ''
  const originalPo = original.po_number ?? ''

  const patch: InvoicePatch = { audit_reason: reason }
  if (notes !== originalNotes) patch.notes = notes
  if (po !== originalPo) patch.po_number = po
  if (notes === originalNotes && po === originalPo) errors._ = 'Nothing to save'

  if (Object.keys(errors).length > 0) return { errors }
  return { value: patch }
}

/**
 * Merges a fresh invoice response into the Notes & PO form without wiping
 * what the user is typing. A field is dirty when its form value differs
 * from the value it was last seeded from: a dirty field keeps the user's
 * text, an untouched field adopts the incoming server value, and the seeded
 * baseline always moves to the incoming value (so a later refetch of the
 * same server state still keeps the typed text). Null incoming values mean
 * an empty field.
 */
export function mergeNotesPoSeed(
  state: { notes: string; po_number: string },
  seeded: { notes: string; po_number: string },
  incoming: { notes: string | null; po_number: string | null },
): {
  values: { notes: string; po_number: string }
  seeded: { notes: string; po_number: string }
} {
  const nextSeeded = {
    notes: incoming.notes ?? '',
    po_number: incoming.po_number ?? '',
  }
  return {
    values: {
      notes: state.notes !== seeded.notes ? state.notes : nextSeeded.notes,
      po_number: state.po_number !== seeded.po_number ? state.po_number : nextSeeded.po_number,
    },
    seeded: nextSeeded,
  }
}

/** The Send confirmation. The courtesy copies are the backend's `delivery.cc`. */
export function sendConfirmText(
  settings: Pick<Settings, 'agency_email'> | null | undefined,
  invoice: Pick<Invoice, 'delivery'> | Invoice,
): string {
  const email = settings?.agency_email ?? ''
  const cc = invoice.delivery?.cc ?? []
  return `Send to ${email} with copies to ${cc.length > 0 ? cc.join(', ') : 'nobody'}?`
}

/** The Delete confirmation, in the design's words. */
export function deleteConfirmText(): string {
  return 'Delete this invoice? The next calculation recreates it if the charge is still due. To stop billing a fee, change or delete the placement.'
}
