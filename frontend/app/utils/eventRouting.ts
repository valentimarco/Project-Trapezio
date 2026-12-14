import type { ChangedEvent, ProgressEvent } from '~/types'
import {
  NOTIFICATION_KINDS,
  notificationColor,
  type WireNotification,
} from './notificationKinds'
import { qk } from './queryKeys'

/**
 * Query keys refreshed when the SSE connection comes back or the tab
 * becomes visible: the vitals plus the invoice prefix, which covers both
 * the invoices list and any open invoice detail (and its preview), so a
 * missed `invoice_sent`/`invoice_send_failed` cannot leave a page spinning
 * on "Sending…".
 */
export const REFETCH_VITAL_KEYS: readonly (readonly unknown[])[] = [
  qk.dashboard,
  qk.invoices.all,
  qk.notifications,
]

/**
 * Pure event routing: the design's dispatch table ("Human in the loop:
 * the model"), from one SSE frame to the cache invalidations, import
 * patches and toasts it causes. No store access, no side effects —
 * replay suppression and persistence live in the events store, so this
 * table stays trivially testable and one place to read.
 */

export type { NotificationKind, WireNotification } from './notificationKinds'

/** The three frames of `/events`; for a notification the SSE id equals `data.id`. */
export type GyverEvent =
  | { type: 'notification'; id: string; data: WireNotification }
  | { type: 'progress'; data: ProgressEvent }
  | { type: 'changed'; data: ChangedEvent }

/** The SSE event names the stream carries. */
export type FrameKind = GyverEvent['type']

/** One `MessageEvent`-shaped frame: the served `data` line and its optional SSE id. */
export interface SseFrame {
  data: unknown
  lastEventId?: string
}

/**
 * Parses one SSE frame into a `GyverEvent`, or null when the frame is
 * malformed. Shared by the global `/events` stream and the per-import
 * `/events/jobs/{id}` stream, so both accept exactly the same frames and
 * neither throws on bad JSON.
 */
export function parseFrame(kind: FrameKind, frame: SseFrame): GyverEvent | null {
  let data: unknown
  try {
    data = JSON.parse(typeof frame.data === 'string' ? frame.data : '')
  } catch {
    return null
  }
  if (!isRecord(data)) return null

  if (kind === 'notification') {
    // The stream sets the SSE id to the notification's id; accept either.
    const id = typeof data.id === 'string' && data.id ? data.id : (typeof frame.lastEventId === 'string' ? frame.lastEventId : '')
    if (!id || typeof data.kind !== 'string') return null
    return { type: 'notification', id, data: data as WireNotification }
  }
  if (kind === 'progress') {
    if (typeof data.import_job_id !== 'string' || !isRecord(data.counters)) return null
    return { type: 'progress', data: data as ProgressEvent }
  }
  if (typeof data.resource !== 'string') return null
  return { type: 'changed', data: data as ChangedEvent }
}

/** What routing one event does to the app. */
export type EventAction =
  | { invalidate: unknown[] }
  | { patchImport: { id: string; counters: Record<string, number> } }
  | { toast: { title: string; color: string; to?: string; actionLabel?: string } }

function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === 'object' && v !== null
}

/** The notification's payload, whatever its kind, as a plain record. */
function payloadOf(n: WireNotification): Record<string, unknown> {
  return isRecord(n.payload) ? n.payload as Record<string, unknown> : {}
}

/** A count read from a payload; 0 when the field is absent or malformed. */
function num(v: unknown): number {
  return typeof v === 'number' ? v : 0
}

/** `changed` resource → the list query of that resource. */
const CHANGED_LIST_KEYS: Record<ChangedEvent['resource'], unknown[]> = {
  invoices: qk.invoices.all,
  clients: qk.clients.all,
  dashboard: qk.dashboard,
  billing_runs: qk.runs.all,
  templates: qk.templates.all,
}

/** `changed` resources that also have per-record queries. */
const CHANGED_ONE_KEYS: Partial<Record<ChangedEvent['resource'], (id: string) => unknown[]>> = {
  invoices: qk.invoices.one,
  clients: qk.clients.one,
  templates: qk.templates.one,
}

/** `changed {resource, ids?}` → invalidate the resource's list, then each named record. */
function changedActions(d: ChangedEvent): EventAction[] {
  // The resource comes off the wire: unknown names degrade to "no action".
  const list = (CHANGED_LIST_KEYS as Record<string, unknown[]>)[d.resource]
  if (!list) return []
  const actions: EventAction[] = [{ invalidate: list }]
  const one = (CHANGED_ONE_KEYS as Record<string, ((id: string) => unknown[]) | undefined>)[d.resource]
  for (const id of d.ids ?? []) {
    if (one) actions.push({ invalidate: one(id) })
  }
  return actions
}

/** A notification → the dispatch table's row for its kind. */
function notificationActions(n: WireNotification): EventAction[] {
  const p = payloadOf(n)

  switch (n.kind) {
    // A stage change: refresh that import's list row and, if open, its detail.
    case 'gyver_stage': {
      const id = typeof p.import_job_id === 'string' ? p.import_job_id : n.import_job_id
      if (!id) return []
      return [{ invalidate: qk.imports.one(id) }, { invalidate: qk.imports.all }]
    }

    // Import kinds that need the user: refresh the import + dashboard, toast a link to it.
    case 'review_ready':
    case 'matches_ready':
    case 'conflicts_ready':
    case 'completed':
    case 'failed':
    case 'commit_failed':
    case 'duplicate_upload': {
      const actions: EventAction[] = []
      if (n.import_job_id) {
        actions.push({ invalidate: qk.imports.one(n.import_job_id) }, { invalidate: qk.imports.all })
      }
      actions.push({ invalidate: qk.dashboard })
      const to = NOTIFICATION_KINDS[n.kind].link(n)
      actions.push({
        toast: {
          title: n.title,
          color: notificationColor(n.kind),
          ...(to ? { to } : {}),
          actionLabel: 'Open',
        },
      })
      return actions
    }

    // New clients from a commit: refresh dashboard + clients; toast "set the rules".
    case 'clients_created': {
      const count = typeof p.count === 'number' ? p.count : Array.isArray(p.client_ids) ? p.client_ids.length : 0
      return [
        { invalidate: qk.dashboard },
        { invalidate: qk.clients.all },
        {
          toast: {
            title: count === 1 ? '1 new client needs billing rules' : `${count} new clients need billing rules`,
            color: notificationColor('clients_created'),
            to: NOTIFICATION_KINDS.clients_created.link(n),
            actionLabel: 'Set rules',
          },
        },
      ]
    }

    // Billing runs: refresh dashboard + invoices; toast the outcome.
    case 'billing_run_completed': {
      const counts = isRecord(p.counts) ? p.counts : {}
      return [
        { invalidate: qk.dashboard },
        { invalidate: qk.invoices.all },
        {
          toast: {
            title: `Billing run done: ${num(counts.created)} new, ${num(counts.blocked)} blocked, ${num(counts.ready_for_review)} ready`,
            color: notificationColor('billing_run_completed'),
            to: NOTIFICATION_KINDS.billing_run_completed.link(n),
            actionLabel: 'Open',
          },
        },
      ]
    }
    case 'billing_run_failed':
      return [
        { invalidate: qk.dashboard },
        { invalidate: qk.invoices.all },
        { toast: { title: n.title, color: notificationColor('billing_run_failed'), to: NOTIFICATION_KINDS.billing_run_failed.link(n), actionLabel: 'Open' } },
      ]

    // One invoice: refresh the whole invoices prefix (open detail, list and
    // Home sources) + dashboard; toast the delivery outcome.
    case 'invoice_sent':
    case 'invoice_send_failed': {
      const actions: EventAction[] = [
        { invalidate: qk.invoices.all },
        { invalidate: qk.dashboard },
      ]
      actions.push({
        toast: {
          title: n.title,
          color: notificationColor(n.kind),
          to: NOTIFICATION_KINDS[n.kind].link(n),
          actionLabel: 'Open',
        },
      })
      return actions
    }

    // The table is exhaustive for today's contract; unknown kinds do nothing.
    default:
      return []
  }
}

/** Routes one event to its actions — the design's dispatch table, pure. */
export function routeEvent(e: GyverEvent): EventAction[] {
  switch (e.type) {
    // Live counters: patch the cached import in place, no refetch.
    case 'progress':
      return [{ patchImport: { id: e.data.import_job_id, counters: e.data.counters as Record<string, number> } }]
    case 'changed':
      return changedActions(e.data)
    case 'notification':
      return notificationActions(e.data)
  }
}
