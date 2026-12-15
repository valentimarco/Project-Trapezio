import { defineStore } from 'pinia'
import { ref } from 'vue'
import type { ClientsCreatedPayload, StageEvent } from '~/types'
import { routeEvent, parseFrame, type EventAction, type FrameKind, type GyverEvent } from '../utils/eventRouting'
import type { WireNotification } from '../utils/notificationKinds'

/**
 * The one global SSE connection and the event bookkeeping around it
 * (design, "Human in the loop: the model").
 *
 * - the last notification id is persisted, and reconnects ask the server
 *   to resume after it (`?last_event_id=`) — a browser `EventSource`
 *   cannot send the header on its first connect. A first visit seeds
 *   the id from the newest inbox notification, so the stored backlog
 *   arrives as hydration, not a flood of toasts;
 * - a notification with an id ≤ the persisted one is a replay: it is
 *   hydration (invalidations, stage history) and never toasts;
 * - routing is pure (`routeEvent`); this store decides replay and
 *   records state, and the client plugin applies the actions — so the
 *   store stays unit-testable without a query cache or a toaster.
 */

/** Shown as the sidebar connection badge. */
export type ConnectionState = 'connecting' | 'live' | 'reconnecting'

/** What the flow page's "new clients need billing rules" alert reads. */
export interface ClientsCreatedInfo {
  client_ids: string[]
  count: number
}

const LS_KEY = 'gyver.lastEventId'
/** Stage events kept per import (the stepper's history). */
const MAX_STAGE_EVENTS = 200

interface RecordedStageEvent {
  id: string
  payload: StageEvent
}

function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === 'object' && v !== null
}

/** Reads the persisted id; null when storage is blocked (SecurityError) or empty. */
function readLastSeenId(): string | null {
  try {
    return localStorage.getItem(LS_KEY)
  } catch {
    return null // storage blocked: run without the id
  }
}

/** Persists the id; when storage cannot be written it lives in memory only. */
function persistLastSeenId(id: string) {
  try {
    localStorage.setItem(LS_KEY, id)
  } catch {
    // QuotaExceededError and friends: the ref still holds the id.
  }
}

/**
 * The newest notification id (the inbox is newest-first, so one item is
 * enough) for a first visit: the stream can then resume after it, and the
 * stored backlog is hydrated instead of toasted. Offline, blocked or a
 * bad response → null: connect without an id and accept the replay.
 */
async function seedLastEventId(fetchFn: typeof fetch, base: string): Promise<string | null> {
  try {
    const res = await fetchFn(`${base}/notifications?limit=1`)
    if (!res.ok) return null
    const body = (await res.json()) as { items?: { id?: unknown }[] }
    const id = body.items?.[0]?.id
    return typeof id === 'string' ? id : null
  } catch {
    return null
  }
}

export const useEventsStore = defineStore('events', () => {
  /** SSE state; the browser retries a dropped stream itself. */
  const connection = ref<ConnectionState>('connecting')
  /** Last notification id seen (UUIDv7: a plain string compare orders by time); persisted. */
  const lastSeenId = ref<string | null>(readLastSeenId())
  /** import_job_id → its stage events keyed and sorted by notification id (internal, reactive). */
  const stageEventsByImport = ref<Record<string, RecordedStageEvent[]>>({})
  /** import_job_id → the latest `clients_created` payload (internal, reactive). */
  const clientsCreatedByImport = ref<Record<string, ClientsCreatedInfo>>({})

  const eventListeners = new Set<(e: GyverEvent, replay: boolean) => void>()
  const actionListeners = new Set<(actions: EventAction[], e: GyverEvent, replay: boolean) => void>()

  let source: EventSource | null = null
  let connecting = false
  let warnedBadFrame = false

  function warnBadFrame(detail: string) {
    if (!warnedBadFrame) {
      warnedBadFrame = true
      console.warn(`[gyver] ignoring a malformed SSE frame: ${detail}`)
    }
  }

  /** The stage events seen for one import, sorted by notification id (the stepper's history). */
  function stageEvents(importId: string): StageEvent[] {
    return (stageEventsByImport.value[importId] ?? []).map(event => event.payload)
  }

  /** The latest `clients_created` notification for one import, replays included. */
  function clientsCreated(importId: string): ClientsCreatedInfo | undefined {
    return clientsCreatedByImport.value[importId]
  }

  // Recorded for every `gyver_stage`, replayed or not: a replay is exactly
  // how a freshly opened import flow gets its full stage history back. Both
  // streams may deliver the same notification: dedupe by notification id and
  // keep the list sorted by id (UUIDv7 orders by time), so "newest" is the
  // highest id regardless of arrival order. The cap drops the oldest ids.
  function recordStageEvent(n: WireNotification) {
    if (!isRecord(n.payload)) return
    const p = n.payload as Record<string, unknown>
    if (typeof p.import_job_id !== 'string' || typeof p.stage !== 'string' || typeof p.phase !== 'string') return
    const list = stageEventsByImport.value[p.import_job_id] ?? []
    if (list.some(item => item.id === n.id)) return
    list.push({ id: n.id, payload: n.payload as unknown as StageEvent })
    list.sort((a, b) => (a.id < b.id ? -1 : a.id > b.id ? 1 : 0))
    if (list.length > MAX_STAGE_EVENTS) list.splice(0, list.length - MAX_STAGE_EVENTS)
    stageEventsByImport.value[p.import_job_id] = list
  }

  // The newest `clients_created` wins; a replay fills it like a live frame,
  // because a freshly opened flow only has its own replayed history.
  function recordClientsCreated(n: WireNotification) {
    if (!isRecord(n.payload)) return
    const p = n.payload as Partial<ClientsCreatedPayload>
    if (typeof p.import_job_id !== 'string' || !Array.isArray(p.client_ids) || typeof p.count !== 'number') return
    if (!p.client_ids.every(id => typeof id === 'string')) return
    clientsCreatedByImport.value[p.import_job_id] = { client_ids: p.client_ids, count: p.count }
  }

  /**
   * Routes one event and returns the actions to apply (toasts already
   * dropped for replays). `{ live: true }` forces the fresh path: the
   * event is never treated as a replay and does not move the last-seen cursor.
   *
   * `{ history: true }` marks a per-import stream's history: the event is
   * always a replay (no toasts, invalidations and bookkeeping kept,
   * listeners hear `isReplay === true`) and never reads or moves the
   * last-seen cursor — the global stream owns the cursor and the toasts.
   * If both flags are passed, `history` wins.
   */
  function ingest(e: GyverEvent, opts: { live?: boolean; history?: boolean } = {}): EventAction[] {
    const history = opts.history === true
    let replay = history
    if (e.type === 'notification') {
      if (!history) {
        replay = opts.live !== true && lastSeenId.value !== null && e.id <= lastSeenId.value
        // Only real stream frames move the persisted id: a `live` event may
        // carry an id that is not from the server's UUIDv7 sequence and
        // would poison every later replay check.
        if (opts.live !== true && (lastSeenId.value === null || e.id > lastSeenId.value)) {
          lastSeenId.value = e.id
          persistLastSeenId(e.id)
        }
      }
      if (e.data.kind === 'gyver_stage') recordStageEvent(e.data)
      if (e.data.kind === 'clients_created') recordClientsCreated(e.data)
    }

    const routed = routeEvent(e)
    // Replay/history is hydration of state the page already loaded: no
    // toasts and no invalidations. Patch actions still apply.
    const actions = replay
      ? routed.filter(a => !('toast' in a) && !('invalidate' in a))
      : routed
    for (const fn of eventListeners) fn(e, replay)
    for (const fn of actionListeners) fn(actions, e, replay)
    return actions
  }

  /** Every ingested event, with its replay flag (the bell listens here). */
  function onEvent(fn: (e: GyverEvent, replay: boolean) => void): () => void {
    eventListeners.add(fn)
    return () => { eventListeners.delete(fn) }
  }

  /** The actions each ingest computed — the client plugin applies them. */
  function onActions(fn: (actions: EventAction[], e: GyverEvent, replay: boolean) => void): () => void {
    actionListeners.add(fn)
    return () => { actionListeners.delete(fn) }
  }

  function handleFrame(kind: FrameKind, ev: { data: unknown; lastEventId?: string }) {
    const event = parseFrame(kind, ev)
    if (!event) {
      warnBadFrame(`${kind} frame is malformed`)
      return
    }
    ingest(event)
  }

  /**
   * Opens the global `/events` stream. Idempotent: a second call is a
   * no-op while a connection exists — and while a first visit is still
   * probing the inbox for its newest id. `factory` replaces
   * `new EventSource` and `fetchFn` replaces `fetch` (tests, and nothing
   * else); without a factory there is nothing to open in an environment
   * that has no native `EventSource`.
   */
  async function connect(factory?: (url: string) => EventSource, fetchFn: typeof fetch = fetch) {
    if (source || connecting) return
    // Set before the first await: a connect arriving during the probe no-ops.
    connecting = true
    connection.value = 'connecting'
    try {
      const base = useRuntimeConfig().public.apiUrl
      // First visit (no stored id): seed from the newest notification so
      // the server resumes after it instead of replaying the whole
      // backlog at us as fresh toasts.
      if (lastSeenId.value === null) {
        const seeded = await seedLastEventId(fetchFn, base)
        if (seeded) {
          lastSeenId.value = seeded
          persistLastSeenId(seeded)
        }
      }
      const last = lastSeenId.value
      const url = `${base}/events${last ? `?last_event_id=${encodeURIComponent(last)}` : ''}`
      const src = factory
        ? factory(url)
        : typeof EventSource === 'undefined' ? null : new EventSource(url)
      if (!src) return
      source = src

      src.onopen = () => { connection.value = 'live' }
      // The browser retries with `Last-Event-ID` on its own; the missed
      // events come back as fresh ones and toast normally.
      src.onerror = () => { connection.value = 'reconnecting' }
      src.addEventListener('notification', ev => handleFrame('notification', ev))
      src.addEventListener('progress', ev => handleFrame('progress', ev))
      src.addEventListener('changed', ev => handleFrame('changed', ev))
    } finally {
      connecting = false
    }
  }

  return {
    connection,
    lastSeenId,
    stageEvents,
    clientsCreated,
    connect,
    ingest,
    onEvent,
    onActions,
  }
})
