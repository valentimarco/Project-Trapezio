import { describe, expect, it } from 'vitest'
import type { Dashboard } from '../../app/types'
import { INVOICE_TABS, invoiceTabCounts, invoiceTabQuery, normalizeTab } from '../../app/utils/invoiceTabs'

/**
 * The invoices list's status tabs (design, "Page layouts → Invoices list").
 * A tab is a `GET /invoices` filter and a dashboard count; nothing is
 * derived here — "Issued" is the `issued` status (unpaid by construction,
 * `paid` is its own status) and "Overdue" is the backend's `overdue` flag.
 */

/** A full dashboard with only the invoice counters a test cares about. */
function dash(over: Partial<Dashboard['invoices']>): Dashboard {
  return {
    imports_needs_action: 0,
    imports_running: 0,
    clients_rules_missing: 0,
    invoices: {
      blocked: 0,
      ready_for_review: 0,
      issued_unpaid: 0,
      overdue: 0,
      send_failed: 0,
      unpaid_total: '0.00',
      overdue_total: '0.00',
      ...over,
    },
    last_billing_run: null,
  }
}

describe('invoiceTabs', () => {
  it('tab query', () => {
    expect(invoiceTabQuery('ready')).toEqual({ status: 'ready_for_review' }); expect(invoiceTabQuery('overdue')).toEqual({ overdue: true })
    expect(invoiceTabQuery('issued')).toEqual({ status: 'issued' }); expect(invoiceTabQuery('all')).toEqual({})
  })

  it('tab counts are the backend numbers', () => {
    expect(invoiceTabCounts(dash({ blocked: 12, ready_for_review: 4, issued_unpaid: 8, overdue: 2 })))
      .toEqual({ blocked: 12, ready: 4, issued: 8, overdue: 2, paid: undefined, all: undefined })
  })

  it('blocked and paid map to their statuses', () => {
    expect(invoiceTabQuery('blocked')).toEqual({ status: 'blocked' })
    expect(invoiceTabQuery('paid')).toEqual({ status: 'paid' })
  })

  it('every tab maps to exactly one query', () => {
    expect(invoiceTabQuery('blocked')).toEqual({ status: 'blocked' })
    expect(invoiceTabQuery('ready')).toEqual({ status: 'ready_for_review' })
    expect(invoiceTabQuery('issued')).toEqual({ status: 'issued' })
    expect(invoiceTabQuery('overdue')).toEqual({ overdue: true })
    expect(invoiceTabQuery('paid')).toEqual({ status: 'paid' })
    expect(invoiceTabQuery('all')).toEqual({})
  })

  it('lists the tabs in the wireframe order and labels', () => {
    expect(INVOICE_TABS.map(tab => tab.value))
      .toEqual(['blocked', 'ready', 'issued', 'overdue', 'paid', 'all'])
    expect(INVOICE_TABS.map(tab => tab.label))
      .toEqual(['Blocked', 'Ready', 'Issued', 'Overdue', 'Paid', 'All'])
  })

  it('normalizeTab defaults to blocked, never to all', () => {
    expect(normalizeTab(undefined)).toBe('blocked')
    expect(normalizeTab(null)).toBe('blocked')
    expect(normalizeTab('')).toBe('blocked')
    expect(normalizeTab('nope')).toBe('blocked')
    expect(normalizeTab(3)).toBe('blocked')
    expect(normalizeTab(['paid'])).toBe('blocked')
    expect(normalizeTab('paid')).toBe('paid')
    expect(normalizeTab('overdue')).toBe('overdue')
  })

  it('counts tolerate a missing invoices object', () => {
    expect(invoiceTabCounts({} as Dashboard)).toEqual({
      blocked: undefined,
      ready: undefined,
      issued: undefined,
      overdue: undefined,
      paid: undefined,
      all: undefined,
    })
    expect(invoiceTabCounts(undefined)).toEqual({
      blocked: undefined,
      ready: undefined,
      issued: undefined,
      overdue: undefined,
      paid: undefined,
      all: undefined,
    })
  })

  it('paid and all have no backend number, and send_failed is not a tab', () => {
    const counts = invoiceTabCounts(dash({ blocked: 1, send_failed: 9 }))
    expect(counts.paid).toBeUndefined()
    expect(counts.all).toBeUndefined()
    expect(Object.keys(counts)).toEqual(['blocked', 'ready', 'issued', 'overdue', 'paid', 'all'])
  })
})
