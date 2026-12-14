import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useEventsStore } from '../../app/stores/events'
import type { EventAction, GyverEvent, WireNotification } from '../../app/utils/eventRouting'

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

/** A frame the fake can emit: the JSON string plus the SSE id. */
type Frame = { data: string; lastEventId?: string }

/** EventSource stand-in: settable `onopen`/`onerror`, `addEventListener`, `close`, `emit()`. */
function fakeEventSource(): EventSource & { emit: (type: string, ev: Frame) => void } {
  const listeners: Record<string, (ev: Frame) => void> = {}
  const fake = {
    onopen: null as (() => void) | null,
    onerror: null as (() => void) | null,
    addEventListener: (type: string, fn: (ev: Frame) => void) => { listeners[type] = fn },
    close: () => {},
    emit: (type: string, ev: Frame) => { listeners[type]?.(ev) },
  }
  return fake as unknown as EventSource & { emit: (type: string, ev: Frame) => void }
}

describe('useEventsStore', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    localStorage.clear()
  })

  it('ingest suppresses toasts for replayed ids', () => {
    const s = useEventsStore(); s.lastSeenId = '0193f000-0000-7000-8000-000000000005'
    const old = s.ingest(n('failed', {}, 'I', 'x', '0193f000-0000-7000-8000-000000000004'))
    expect(old.some(a => 'toast' in a)).toBe(false); expect(old.some(a => 'invalidate' in a)).toBe(true)
    const fresh = s.ingest(n('failed', {}, 'I', 'x', '0193f000-0000-7000-8000-000000000006'))
    expect(fresh.some(a => 'toast' in a)).toBe(true); expect(s.lastSeenId).toBe('0193f000-0000-7000-8000-000000000006')
  })
  it('connect appends last_event_id', () => {
    const urls: string[] = []; const s = useEventsStore(); s.lastSeenId = 'abc'
    s.connect(u => { urls.push(u); return fakeEventSource() })
    expect(urls[0]).toBe('http://localhost:8080/events?last_event_id=abc')
  })
  it('mock events marked live always toast', () => {
    const s = useEventsStore(); s.lastSeenId = 'zzzz'
    expect(s.ingest(n('invoice_send_failed', {}, null, 'Send failed', 'aaaa'), { live: true }).some(a => 'toast' in a)).toBe(true)
  })

  it('ingest persists the last seen id', () => {
    const s = useEventsStore()
    s.ingest(n('completed', {}, 'I', 'Done', '0193f000-0000-7000-8000-000000000009'))
    expect(localStorage.getItem('gyver.lastEventId')).toBe('0193f000-0000-7000-8000-000000000009')
  })
  it('stage events are recorded per import, capped at 200', () => {
    const s = useEventsStore()
    for (let i = 0; i < 205; i++) {
      s.ingest(n('gyver_stage', { import_job_id: 'I', stage: 'split', phase: 'started' }, 'I', 't', `0193f000-0000-7000-8000-${(i + 1).toString().padStart(12, '0')}`))
    }
    expect(s.stageEvents('I')).toHaveLength(200)
    expect(s.stageEvents('J')).toEqual([])
  })
  it('onEvent hears every event with its replay flag and unsubscribes', () => {
    const s = useEventsStore(); s.lastSeenId = '0193f000-0000-7000-8000-000000000005'
    const seen: boolean[] = []
    const off = s.onEvent((e, replay) => { seen.push(replay) })
    s.ingest(n('failed', {}, 'I', 'x', '0193f000-0000-7000-8000-000000000004'))
    s.ingest(n('failed', {}, 'I', 'x', '0193f000-0000-7000-8000-000000000006'))
    off()
    s.ingest(n('failed', {}, 'I', 'x', '0193f000-0000-7000-8000-000000000007'))
    expect(seen).toEqual([true, false])
  })
  it('connect is idempotent while connected', () => {
    const urls: string[] = []
    const s = useEventsStore()
    s.connect(u => { urls.push(u); return fakeEventSource() })
    s.connect(u => { urls.push(u); return fakeEventSource() })
    expect(urls).toHaveLength(1)
  })
  it('stream frames are ingested and drive the connection state', () => {
    const s = useEventsStore()
    const src = fakeEventSource()
    const seen: EventAction[][] = []
    s.onActions(actions => { seen.push(actions) })
    s.connect(() => src)

    src.onerror?.()
    expect(s.connection).toBe('reconnecting')
    src.onopen?.()
    expect(s.connection).toBe('live')

    src.emit('notification', { data: JSON.stringify(n('completed', {}, 'I', 'Done', '0193f000-0000-7000-8000-000000000002').data), lastEventId: '0193f000-0000-7000-8000-000000000002' })
    expect(s.lastSeenId).toBe('0193f000-0000-7000-8000-000000000002')
    expect(seen[0]?.some(a => 'toast' in a)).toBe(true)

    src.emit('progress', { data: JSON.stringify({ import_job_id: 'I', counters: { done_chunks: 1, total_chunks: 2 } }) })
    expect(seen[1]).toEqual([{ patchImport: { id: 'I', counters: { done_chunks: 1, total_chunks: 2 } } }])

    src.emit('changed', { data: JSON.stringify({ resource: 'clients' }) })
    expect(seen[2]).toEqual([{ invalidate: ['clients'] }])
  })
  it('a replayed stream frame keeps invalidations, drops toasts', () => {
    const s = useEventsStore(); s.lastSeenId = '0193f000-0000-7000-8000-000000000009'
    const src = fakeEventSource()
    const seen: EventAction[][] = []
    s.onActions(actions => { seen.push(actions) })
    s.connect(() => src)
    src.emit('notification', { data: JSON.stringify(n('failed', {}, 'I', 'x', '0193f000-0000-7000-8000-000000000004').data), lastEventId: '0193f000-0000-7000-8000-000000000004' })
    expect(seen[0]?.some(a => 'toast' in a)).toBe(false)
    expect(seen[0]?.some(a => 'invalidate' in a)).toBe(true)
  })
  it('a malformed frame is ignored without crashing the stream', () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const s = useEventsStore()
    const src = fakeEventSource()
    s.connect(() => src)
    src.emit('notification', { data: 'not json' })
    src.emit('notification', { data: '{"kind":"completed"}' }) // no id
    src.emit('progress', { data: '{"counters":{}}' }) // no import_job_id
    src.emit('changed', { data: JSON.stringify({ resource: 'invoices' }) }) // valid
    expect(s.lastSeenId).toBeNull()
    expect(warn).toHaveBeenCalledTimes(1) // once, not once per bad frame
    warn.mockRestore()
  })
})
