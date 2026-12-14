import { defineStore } from 'pinia'
import { ref } from 'vue'
import type { ChangedEvent, ProgressEvent, StageEvent } from '~/types'
import { routeEvent, type EventAction, type GyverEvent, type WireNotification } from '../utils/eventRouting'

/**
 * The one global SSE connection and the event bookkeeping around it
 * (design, "Human in the loop: the model").
 *
 * - the last notification id is persisted, and reconnects ask the server
 *   to resume after it (`?last_event_id=`) — a browser `EventSource`
 *   cannot send the header on its first connect;
 * - a notification with an id ≤ the persisted one is a replay: it is
 *   hydration (invalidations, stage history) and never toasts;
 * - routing is pure (`routeEvent`); this store decides replay and
 *   records state, and the client plugin applies the actions — so the
 *   store stays unit-testable without a query cache or a toaster.
 */

/** Shown as the sidebar connection badge. */
export type ConnectionState = 'connecting' | 'live' | 'reconnecting'

const LS_KEY = 'gyver.lastEventId'
/** Stage events kept per import (the stepper's history). */
const MAX_STAGE_EVENTS = 200

function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === 'object' && v !== null
}

export const useEventsStore = defineStore('events', () => {
  /** SSE state; the browser retries a dropped stream itself. */
  const connection = ref<ConnectionState>('connecting')
  /** Last notification id seen (UUIDv7: a plain string compare orders by time); persisted. */
  const lastSeenId = ref<string | null>(localStorage.getItem(LS_KEY))
  /** import_job_id → its stage events, oldest first (internal, reactive). */
  const stageEventsByImport = ref<Record<string, StageEvent[]>>({})

  const eventListeners = new Set<(e: GyverEvent, replay: boolean) => void>()
  const actionListeners = new Set<(actions: EventAction[], e: GyverEvent, replay: boolean) => void>()

  let source: EventSource | null = null
  let warnedBadFrame = false

  function warnBadFrame(detail: string) {
    if (!warnedBadFrame) {
      warnedBadFrame = true
      console.warn(`[gyver] ignoring a malformed SSE frame: ${detail}`)
    }
  }

  /** The stage events seen for one import, oldest first (the stepper's history). */
  function stageEvents(importId: string): StageEvent[] {
    return stageEventsByImport.value[importId] ?? []
  }

  // Recorded for every `gyver_stage`, replayed or not: a replay is exactly
  // how a freshly opened import flow gets its full stage history back.
  function recordStageEvent(n: WireNotification) {
    if (!isRecord(n.payload)) return
    const p = n.payload as Record<string, unknown>
    if (typeof p.import_job_id !== 'string' || typeof p.stage !== 'string' || typeof p.phase !== 'string') return
    const list = stageEventsByImport.value[p.import_job_id] ?? []
    list.push(n.payload as unknown as StageEvent)
    if (list.length > MAX_STAGE_EVENTS) list.splice(0, list.length - MAX_STAGE_EVENTS)
    stageEventsByImport.value[p.import_job_id] = list
  }

  /**
   * Routes one event and returns the actions to apply (toasts already
   * dropped for replays). `{ live: true }` forces the fresh path — the
   * mock emitter uses it, so scripted events always surface.
   */
  function ingest(e: GyverEvent, opts: { live?: boolean } = {}): EventAction[] {
    let replay = false
    if (e.type === 'notification') {
      replay = opts.live !== true && lastSeenId.value !== null && e.id <= lastSeenId.value
      if (lastSeenId.value === null || e.id > lastSeenId.value) {
        lastSeenId.value = e.id
        localStorage.setItem(LS_KEY, e.id)
      }
      if (e.data.kind === 'gyver_stage') recordStageEvent(e.data)
    }

    const actions = replay ? routeEvent(e).filter(a => !('toast' in a)) : routeEvent(e)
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

  function handleFrame(kind: 'notification' | 'progress' | 'changed', ev: MessageEvent) {
    let data: unknown
    try {
      data = JSON.parse(typeof ev.data === 'string' ? ev.data : '')
    } catch {
      warnBadFrame('data is not JSON')
      return
    }
    if (!isRecord(data)) {
      warnBadFrame('data is not an object')
      return
    }

    if (kind === 'notification') {
      // The stream sets the SSE id to the notification's id; accept either.
      const id = typeof data.id === 'string' && data.id ? data.id : (typeof ev.lastEventId === 'string' ? ev.lastEventId : '')
      if (!id || typeof data.kind !== 'string') {
        warnBadFrame('notification without id or kind')
        return
      }
      ingest({ type: 'notification', id, data: data as WireNotification })
      return
    }
    if (kind === 'progress') {
      if (typeof data.import_job_id !== 'string' || !isRecord(data.counters)) {
        warnBadFrame('progress without import_job_id/counters')
        return
      }
      ingest({ type: 'progress', data: data as ProgressEvent })
      return
    }
    if (typeof data.resource !== 'string') {
      warnBadFrame('changed without resource')
      return
    }
    ingest({ type: 'changed', data: data as ChangedEvent })
  }

  /**
   * Opens the global `/events` stream. Idempotent while a connection
   * exists. `factory` replaces `new EventSource` (tests, and nothing
   * else); without one there is nothing to open in an environment that
   * has no native `EventSource`.
   */
  function connect(factory?: (url: string) => EventSource) {
    if (source) return
    const base = useRuntimeConfig().public.apiUrl
    const last = lastSeenId.value
    const url = `${base}/events${last ? `?last_event_id=${encodeURIComponent(last)}` : ''}`
    connection.value = 'connecting'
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
  }

  return {
    connection,
    lastSeenId,
    stageEvents,
    connect,
    ingest,
    onEvent,
    onActions,
  }
})
