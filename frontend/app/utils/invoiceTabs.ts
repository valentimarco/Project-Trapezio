import type { Dashboard, InvoiceStatus } from '~/types'

/**
 * The invoices list's status tabs (design, "Page layouts → Invoices list"):
 * Blocked · Ready · Issued · Overdue · Paid · All.
 *
 * A tab is only a `GET /invoices` filter — nothing is derived in the
 * browser. "Issued" is the `issued` status (unpaid by construction:
 * `paid` is its own status), and "Overdue" is the backend's `overdue`
 * flag, which is a subset of issued. The count badges are the dashboard's
 * own numbers; `paid` and `all` have no counter, so they show none.
 */

export type InvoiceTab = 'blocked' | 'ready' | 'issued' | 'overdue' | 'paid' | 'all'

/** The tabs in wireframe order, with the labels the page renders. */
export const INVOICE_TABS: ReadonlyArray<{ value: InvoiceTab; label: string }> = [
  { value: 'blocked', label: 'Blocked' },
  { value: 'ready', label: 'Ready' },
  { value: 'issued', label: 'Issued' },
  { value: 'overdue', label: 'Overdue' },
  { value: 'paid', label: 'Paid' },
  { value: 'all', label: 'All' },
]

/** The `GET /invoices` query parameters one tab maps to. */
export function invoiceTabQuery(tab: InvoiceTab): { status?: InvoiceStatus; overdue?: true } {
  switch (tab) {
    case 'blocked': return { status: 'blocked' }
    case 'ready': return { status: 'ready_for_review' }
    case 'issued': return { status: 'issued' }
    case 'overdue': return { overdue: true }
    case 'paid': return { status: 'paid' }
    default: return {}
  }
}

/**
 * The dashboard's counts per tab, verbatim. `paid` and `all` have no
 * number (the dashboard does not count them) and stay `undefined`, so
 * their labels show no badge. A dashboard without `invoices` (still
 * loading, or an older backend) yields no numbers at all.
 */
export function invoiceTabCounts(d: Dashboard | undefined): Record<InvoiceTab, number | undefined> {
  const invoices = d?.invoices
  return {
    blocked: invoices?.blocked,
    ready: invoices?.ready_for_review,
    issued: invoices?.issued_unpaid,
    overdue: invoices?.overdue,
    paid: undefined,
    all: undefined,
  }
}

/** A route `?tab=` value: a known tab, else the default Blocked tab. */
export function normalizeTab(raw: unknown): InvoiceTab {
  return INVOICE_TABS.some(tab => tab.value === raw) ? raw as InvoiceTab : 'blocked'
}
