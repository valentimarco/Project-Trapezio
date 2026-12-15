import { describe, expect, it } from 'vitest'
import { REFETCH_VITAL_KEYS, routeEvent, type GyverEvent } from '../../app/utils/eventRouting'
import type { WireNotification } from '../../app/utils/notificationKinds'

let seq = 0

/**
 * A notification event: `data` carries the real `Notification` fields
 * (id, kind, import_job_id, title, payload, read_at, created_at) and the
 * SSE id sits outside it, equal to `data.id` as the contract promises.
 */
function n(
  kind: WireNotification['kind'],
  payload: Record<string, unknown>,
  importId: string | null,
  title = 't',
  id = `0193f000-0000-7000-8000-${(++seq).toString().padStart(12, '0')}`,
): GyverEvent {
  return {
    type: 'notification',
    id,
    data: { id, kind, import_job_id: importId, title, payload, read_at: null, created_at: '2026-12-14T10:00:00Z' },
  }
}

describe('routeEvent', () => {
  it('gyver_stage refreshes the import', () => {
    expect(routeEvent(n('gyver_stage', { import_job_id: 'I', stage: 'split', phase: 'started' }, 'I')))
      .toEqual([{ invalidate: ['imports', 'I'] }, { invalidate: ['imports'] }])
  })
  it('conflicts_ready toasts with a link and refreshes dashboard', () => {
    const a = routeEvent(n('conflicts_ready', {}, 'I', 'Conflicts ready: best.xlsx'))
    expect(a).toContainEqual({ invalidate: ['dashboard'] })
    expect(a).toContainEqual({ toast: { title: 'Conflicts ready: best.xlsx', color: 'warning', to: '/imports/I', actionLabel: 'Open' } })
  })
  it('progress patches counters only', () => {
    expect(routeEvent({ type: 'progress', data: { import_job_id: 'I', counters: { done_chunks: 3, total_chunks: 9 } } }))
      .toEqual([{ patchImport: { id: 'I', counters: { done_chunks: 3, total_chunks: 9 } } }])
  })
  it('clients_created toasts set rules', () => {
    const a = routeEvent(n('clients_created', { import_job_id: 'I', client_ids: ['c1', 'c2', 'c3'], count: 3 }, 'I'))
    expect(a).toContainEqual({ invalidate: ['clients'] })
    expect(a).toContainEqual({ toast: { title: '3 new clients need billing rules', color: 'info', to: '/clients?rules_missing=true', actionLabel: 'Set rules' } })
  })
  it('changed invalidates its resource', () => {
    expect(routeEvent({ type: 'changed', data: { resource: 'invoices', ids: ['v1'] } }))
      .toEqual([{ invalidate: ['invoices'] }, { invalidate: ['invoices', 'v1'] }])
  })

  // The rest of the dispatch table: colours from statusColor, links per kind.
  it('completed is a success toast with an Open link', () => {
    const a = routeEvent(n('completed', {}, 'I', 'Import done'))
    expect(a).toContainEqual({ toast: { title: 'Import done', color: 'success', to: '/imports/I', actionLabel: 'Open' } })
    expect(a).toContainEqual({ invalidate: ['dashboard'] })
  })
  it('failed toasts error', () => {
    expect(routeEvent(n('failed', {}, 'I', 'Import failed'))).toContainEqual(
      { toast: { title: 'Import failed', color: 'error', to: '/imports/I', actionLabel: 'Open' } },
    )
  })
  it('one new client reads naturally', () => {
    const a = routeEvent(n('clients_created', { import_job_id: 'I', client_ids: ['c1'], count: 1 }, 'I'))
    expect(a).toContainEqual({ toast: { title: '1 new client needs billing rules', color: 'info', to: '/clients?rules_missing=true', actionLabel: 'Set rules' } })
  })
  it('billing_run_completed toasts the counts and refreshes invoices', () => {
    const a = routeEvent(n('billing_run_completed', { billing_run_id: 'R', trigger: 'manual', counts: { created: 4, recalculated: 2, unchanged: 1, blocked: 3, ready_for_review: 5 }, error: null }, null, 'Billing run'))
    expect(a).toContainEqual({ invalidate: ['invoices'] })
    expect(a).toContainEqual({ toast: { title: 'Billing run done: 4 new, 3 blocked, 5 ready', color: 'success', to: '/invoices', actionLabel: 'Open' } })
  })
  it('invoice notifications refresh the invoices prefix and dashboard', () => {
    for (const [kind, title, color] of [
      ['invoice_send_failed', 'Send failed', 'error'],
      ['invoice_sent', 'Invoice sent', 'success'],
    ] as const) {
      const a = routeEvent(n(kind, { invoice_id: 'v9', client_id: 'c1', client_name: 'Acme', number: null, error: 'SMTP down' }, null, title))
      expect(a).toContainEqual({ invalidate: ['invoices'] })
      expect(a).toContainEqual({ invalidate: ['dashboard'] })
      expect(a).toContainEqual({ toast: { title, color, to: '/invoices/v9', actionLabel: 'Open' } })
      expect(a.some(action => 'invalidate' in action && JSON.stringify(action.invalidate) === JSON.stringify(['invoices', 'v9']))).toBe(false)
    }
  })
  it('changed without ids invalidates only the list', () => {
    expect(routeEvent({ type: 'changed', data: { resource: 'clients' } })).toEqual([{ invalidate: ['clients'] }])
  })
  it('reconnect and tab-visible refetch invalidate dashboard, invoices and notifications', () => {
    expect(REFETCH_VITAL_KEYS).toEqual([['dashboard'], ['invoices'], ['notifications']])
  })
})
