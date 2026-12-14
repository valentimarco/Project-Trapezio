import { describe, expect, it } from 'vitest'
import { routeEvent, type GyverEvent, type WireNotification } from '../../app/utils/eventRouting'
import { NOTIFICATION_KINDS, notificationColor, type NotificationKind } from '../../app/utils/notificationKinds'
import { notificationLink } from '../../app/utils/notificationLink'

let seq = 0

function n(kind: NotificationKind, payload: Record<string, unknown>, importId: string | null): GyverEvent {
  const id = `0193f000-0000-7000-8000-${(++seq).toString().padStart(12, '0')}`
  const data = { id, kind, import_job_id: importId, title: 't', payload, read_at: null, created_at: '2026-12-14T10:00:00Z' } as WireNotification
  return { type: 'notification', id, data }
}

function sample(kind: NotificationKind): GyverEvent {
  if (kind === 'gyver_stage') return n(kind, { import_job_id: 'I', stage: 'split', phase: 'started' }, 'I')
  if (kind === 'clients_created') return n(kind, { import_job_id: 'I', client_ids: ['c1'], count: 1 }, 'I')
  if (kind === 'invoice_sent' || kind === 'invoice_send_failed') return n(kind, { invoice_id: 'v1' }, null)
  if (kind === 'billing_run_completed' || kind === 'billing_run_failed') return n(kind, { counts: {} }, null)
  return n(kind, {}, 'I')
}

describe('notificationKinds', () => {
  it('routeEvent toast colour and link equal the slideover colour and inbox link for every kind', () => {
    const kinds = Object.keys(NOTIFICATION_KINDS) as NotificationKind[]
    for (const kind of kinds) {
      const event = sample(kind)
      const actions = routeEvent(event)
      const toast = actions.find((action): action is Extract<typeof action, { toast: unknown }> => 'toast' in action)
      if (kind === 'gyver_stage') {
        // Stage changes refresh the flow but never toast; the inbox still colours them neutral.
        expect(toast).toBeUndefined()
        expect(notificationColor(kind)).toBe('neutral')
        expect(notificationLink((event as Extract<GyverEvent, { type: 'notification' }>).data)).toBe('/imports/I')
        continue
      }
      expect(toast, `${kind} should toast`).toBeDefined()
      expect(toast!.toast.color, `${kind} toast colour`).toBe(notificationColor(kind))
      expect(toast!.toast.to, `${kind} toast link`).toBe(notificationLink((event as Extract<GyverEvent, { type: 'notification' }>).data))
    }
  })
})
