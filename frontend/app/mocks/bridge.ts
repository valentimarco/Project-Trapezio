import { saveDb, testDb } from './db'
import { useEventsStore } from '../stores/events'
import type { GyverEvent } from '../utils/eventRouting'
import type { NotificationKind, WireNotification } from '../utils/notificationKinds'
import type { ChangedEvent, Client, Notification } from '~/types'

/**
 * The mock side of the event stream. The real SSE stream stays real —
 * the worker does not touch `/events` — and this module (a) gives the
 * mock layer an emitter that pushes SSE-shaped events into the app as
 * if the server had sent them live, and (b) stands in for the
 * `clients_created` notification the backend will emit one day: it
 * copies the created client ids out of a completed import's real
 * report, computing nothing (design, "clients_created stand-in").
 */

/** A UUIDv7-shaped id for anything the mock mints at runtime: notifications, rule block ids, template ids. */
let mockIdSeq = 0
export function mockUuid7(): string {
  const ts = Date.now().toString(16).padStart(12, '0')
  const rand = (++mockIdSeq).toString(16).padStart(12, '0')
  return `${ts.slice(0, 8)}-${ts.slice(8)}-7000-8000-${rand}`
}

/** A UUIDv7-shaped id for stand-in notifications: the events store compares ids as plain strings. */
export function mockNotificationId(): string {
  return mockUuid7()
}

/**
 * Emits an event into the app as if the server had sent it: the
 * notification is stored in the mock db first (the inbox, the bell and
 * a reload all see it), then ingested. Live mock actions (`{ live: true }`)
 * always surface as fresh and never move the persisted last-event id,
 * which mock ids must never poison; `{ history: true }` is for the start
 * scan's backlog — stored, but no toast, no cursor move, no invalidation.
 */
export function mockEmit(e: GyverEvent, opts: { live?: boolean; history?: boolean } = {}): void {
  const db = testDb()
  if (e.type === 'notification') {
    // The billing notification kinds widen the base contract's kind; the
    // wire type allows them, the persisted list is typed with the base.
    db.notifications.push(e.data as unknown as Notification)
    saveDb(db)
  }
  try {
    useEventsStore().ingest(e, opts.history === true ? { history: true } : { live: opts.live !== false })
  } catch {
    // No active pinia (a node test, or before install): the notification
    // is still stored above; only the live routing is skipped.
  }
}

/** A `changed` event for the mock emitter (transient, never stored). */
export function changedEvent(resource: ChangedEvent['resource'], ids?: string[]): GyverEvent {
  return { type: 'changed', data: { resource, ...(ids ? { ids } : {}) } }
}

/**
 * A contract notification for the mock emitter: stored by `mockEmit`
 * and ingested `{ live: true }`. The payload's shape is the kind's
 * (`ClientsCreatedPayload`, `BillingRunPayload`, `InvoicePayload`, …).
 */
export function notificationEvent(kind: NotificationKind, title: string, payload: Record<string, unknown>): GyverEvent {
  const id = mockUuid7()
  return {
    type: 'notification',
    id,
    data: { id, kind, import_job_id: null, title, payload, read_at: null, created_at: new Date().toISOString() } as unknown as WireNotification,
  }
}

/** The bridge's config, set once by `startBridge` (the app calls it exactly once). */
let bridgeConfig: { apiUrl: string; fetchFn: typeof fetch } | null = null

/** Imports whose report is being read right now (keeps a live event and the start scan from doubling up). */
const inFlightImports = new Set<string>()

/** GETs JSON from the real API; null on any failure (down, non-2xx, bad body). */
async function fetchJson(fetchFn: typeof fetch, url: string): Promise<Record<string, unknown> | null> {
  try {
    const res = await fetchFn(url)
    if (!res.ok) return null
    return await res.json() as Record<string, unknown>
  } catch {
    return null
  }
}

function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === 'object' && v !== null
}

/**
 * Reads one completed import's real report. When it created clients,
 * the ids are copied onto overlay entries in the db (full Client
 * copies, name/fee from the real response) and one `clients_created`
 * notification is emitted with them. Either way the import is then
 * `processed` — once ever. An unreachable import is not marked, so a
 * later trigger can retry it.
 */
async function processImport(
  apiUrl: string,
  fetchFn: typeof fetch,
  importId: string,
  mode: 'history' | 'live',
): Promise<void> {
  const db = testDb()
  if (db.processedImports.includes(importId) || inFlightImports.has(importId)) return
  inFlightImports.add(importId)
  try {
    const imp = await fetchJson(fetchFn, `${apiUrl}/imports/${importId}`)
    if (!imp) return

    const report = isRecord(imp.report) ? imp.report : {}
    const created = isRecord(report.created_entities) ? report.created_entities : {}
    const clientIds = Array.isArray(created.clients) ? created.clients.filter((v): v is string => typeof v === 'string') : []
    db.processedImports.push(importId)
    if (clientIds.length === 0) {
      saveDb(db)
      return
    }

    // Overlay entries: a full Client copy from the real response, with the
    // import marked as its creator. In the browser this body comes back
    // through the worker, already DECORATED — the decoration fields are
    // stripped so a decorated body can never freeze them in the overlay:
    // db.rules owns them, the overlay owns only created_by_import_id.
    // A client that cannot be fetched is skipped (no name is invented) —
    // the notification still carries its id.
    for (const id of clientIds) {
      const client = await fetchJson(fetchFn, `${apiUrl}/clients/${id}`)
      if (client && typeof client.id === 'string' && typeof client.name === 'string') {
        const { rules_configured, template_id, created_by_import_id, ...realFields } = client
        const existing = db.clients[id]
        db.clients[id] = {
          ...realFields,
          rules_configured: existing?.rules_configured ?? false,
          template_id: existing?.template_id ?? null,
          created_by_import_id: importId,
        } as unknown as Client
      }
    }

    const n = {
      id: mockNotificationId(),
      kind: 'clients_created',
      import_job_id: importId,
      title: `${clientIds.length} new clients need billing rules`,
      payload: { import_job_id: importId, client_ids: clientIds, count: clientIds.length },
      read_at: null,
      created_at: new Date().toISOString(),
    } as unknown as Notification
    // Stores the notification and persists everything above in one save.
    // The start scan is history (no toast flood); a live completed event
    // surfaces its toast.
    mockEmit(
      { type: 'notification', id: n.id, data: n as unknown as WireNotification },
      mode === 'history' ? { history: true } : { live: true },
    )
  } finally {
    inFlightImports.delete(importId)
  }
}

/** The start scan: the completed imports of the last while (the stream's replay owns the rest of the backlog). */
async function scanCompletedImports(apiUrl: string, fetchFn: typeof fetch): Promise<void> {
  const body = await fetchJson(fetchFn, `${apiUrl}/imports?status=completed&limit=50`)
  const items = isRecord(body) && Array.isArray(body.items) ? body.items : []
  for (const item of items) {
    if (isRecord(item) && typeof item.id === 'string') await processImport(apiUrl, fetchFn, item.id, 'history')
  }
}

/**
 * Watches the real stream for LIVE `completed` notifications and bridges
 * their imports (replays are the start scan's business; the mock's own
 * notifications are skipped). Every `startBridge` call subscribes once —
 * the app calls it exactly once, from `app:mounted`.
 */
export function watchCompletedImports(): () => void {
  const config = bridgeConfig
  const events = useEventsStore()
  return events.onEvent((e, replay) => {
    if (!config || replay || e.type !== 'notification') return
    const data = e.data
    if (data.kind !== 'completed' || !data.import_job_id) return
    if (testDb().notifications.some(n => n.id === e.id)) return // one of the mock's own
    void processImport(config.apiUrl, config.fetchFn, data.import_job_id, 'live')
  })
}

/**
 * Starts the bridge: subscribes to the live stream first (nothing is
 * missed while the scan runs), then scans the already-completed
 * imports once. `apiUrl` defaults to the runtime config; `fetchFn`
 * defaults to the plain global fetch (the worker bypasses what it does
 * not handle; tests substitute a fake).
 */
export async function startBridge(opts: { apiUrl?: string; fetchFn?: typeof fetch } = {}): Promise<void> {
  bridgeConfig = {
    apiUrl: opts.apiUrl ?? useRuntimeConfig().public.apiUrl,
    fetchFn: opts.fetchFn ?? fetch,
  }
  watchCompletedImports()
  await scanCompletedImports(bridgeConfig.apiUrl, bridgeConfig.fetchFn)
}
