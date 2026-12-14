import { describe, expect, it } from 'vitest'
import { notificationLink } from '../../app/utils/notificationLink'
import type { WireNotification } from '../../app/utils/notificationKinds'

/** A notification as `GET /notifications` serves it, with the kind under test. */
function n(kind: WireNotification['kind'], over: Partial<WireNotification> = {}): WireNotification {
  return {
    id: '0193f000-0000-7000-8000-000000000001',
    kind,
    import_job_id: null,
    title: 't',
    payload: {},
    read_at: null,
    created_at: '2026-12-14T10:00:00Z',
    ...over,
  }
}

describe('notificationLink', () => {
  it('import kinds link to their import', () => {
    const kinds = ['review_ready', 'matches_ready', 'conflicts_ready', 'completed', 'failed', 'commit_failed', 'duplicate_upload'] as const
    for (const kind of kinds) {
      expect(notificationLink(n(kind, { import_job_id: 'j1' }))).toBe(`/imports/j1`)
    }
  })

  it('import kinds without an import have no link', () => {
    expect(notificationLink(n('review_ready'))).toBeUndefined()
    expect(notificationLink(n('completed', { import_job_id: null }))).toBeUndefined()
  })

  it('gyver_stage reads the import from the payload first', () => {
    expect(notificationLink(n('gyver_stage', { import_job_id: 'j0', payload: { import_job_id: 'j1' } }))).toBe('/imports/j1')
    expect(notificationLink(n('gyver_stage', { import_job_id: 'j0' }))).toBe('/imports/j0')
    expect(notificationLink(n('gyver_stage'))).toBeUndefined()
  })

  it('invoice kinds link to the invoice, or to the list without one', () => {
    expect(notificationLink(n('invoice_sent', { payload: { invoice_id: 'i1' } }))).toBe('/invoices/i1')
    expect(notificationLink(n('invoice_send_failed', { payload: { invoice_id: 'i2' } }))).toBe('/invoices/i2')
    expect(notificationLink(n('invoice_send_failed'))).toBe('/invoices')
  })

  it('billing run kinds link to the invoices page', () => {
    expect(notificationLink(n('billing_run_completed', { payload: { billing_run_id: 'r1' } }))).toBe('/invoices')
    expect(notificationLink(n('billing_run_failed', { payload: { billing_run_id: 'r2' } }))).toBe('/invoices')
  })

  it('clients_created links to the clients without rules', () => {
    expect(notificationLink(n('clients_created', { payload: { client_ids: ['c1'], count: 1 } }))).toBe('/clients?rules_missing=true')
  })
})
