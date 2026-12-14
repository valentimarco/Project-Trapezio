import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useEventsStore } from '../../app/stores/events'
import type { EventAction, GyverEvent } from '../../app/utils/eventRouting'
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

/** A fetch stand-in for connect's inbox probe, answering with `items`. */
function fetchInbox(items: { id: string }[]): typeof fetch {
  return async () => ({ ok: true, json: async () => ({ items, total: items.length }) }) as unknown as Response
}

/** A fetch stand-in that never answers (offline). */
const fetchRejects: typeof fetch = async () => { throw new Error('offline') }

/** A fetch stand-in answering with a 500. */
const fetchNotOk: typeof fetch = async () => ({ ok: false, status: 500, json: async () => ({}) }) as unknown as Response

/**
 * Replaces the global `localStorage` with one whose named method throws.
 * happy-dom's storage is a proxy that silently ignores method stubbing,
 * and plain reassignment of the global half-applies and throws — so the
 * whole descriptor is swapped with `defineProperty` and restored after.
 */
function throwingLocalStorage(method: 'getItem' | 'setItem'): () => void {
  const descriptor = Object.getOwnPropertyDescriptor(globalThis, 'localStorage')
  const original = globalThis.localStorage
  const fake = {
    length: 0,
    clear: () => {},
    key: () => null,
    removeItem: () => {},
    getItem: (key: string) => {
      if (method === 'getItem') throw new Error('SecurityError')
      return original.getItem(key)
    },
    setItem: (key: string, value: string) => {
      if (method === 'setItem') throw new Error('QuotaExceededError')
      original.setItem(key, value)
    },
  } as unknown as Storage
  Object.defineProperty(globalThis, 'localStorage', { value: fake, writable: true, configurable: true })
  return () => {
    if (descriptor) Object.defineProperty(globalThis, 'localStorage', descriptor)
    else delete (globalThis as { localStorage?: Storage }).localStorage
  }
}

describe('useEventsStore', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    localStorage.clear()
  })

  it('ingest suppresses toasts for replayed ids', () => {
    const s = useEventsStore(); s.lastSeenId = '0193f000-0000-7000-8000-000000000005'
    const old = s.ingest(n('failed', {}, 'I', 'x', '0193f000-0000-7000-8000-000000000004'))
    expect(old.some(a => 'toast' in a)).toBe(false); expect(old.some(a => 'invalidate' in a)).toBe(false)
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

  it('live (mock) events never move or persist the last seen id', () => {
    const s = useEventsStore()
    s.lastSeenId = '0193f000-0000-7000-8000-000000000005'
    s.ingest(n('completed', {}, 'I', 'Done', 'zzzz'), { live: true })
    expect(s.lastSeenId).toBe('0193f000-0000-7000-8000-000000000005')
    expect(localStorage.getItem('gyver.lastEventId')).toBeNull()
  })
  it('ingest persists the last seen id', () => {
    const s = useEventsStore()
    s.ingest(n('completed', {}, 'I', 'Done', '0193f000-0000-7000-8000-000000000009'))
    expect(localStorage.getItem('gyver.lastEventId')).toBe('0193f000-0000-7000-8000-000000000009')
  })
  it('the store initialises when storage cannot be read', () => {
    const restore = throwingLocalStorage('getItem')
    try {
      const s = useEventsStore()
      expect(s.lastSeenId).toBeNull()
    } finally {
      restore()
    }
  })
  it('ingest still returns actions when storage cannot be written', () => {
    const s = useEventsStore()
    const restore = throwingLocalStorage('setItem')
    try {
      const seen: EventAction[][] = []
      s.onActions(actions => { seen.push(actions) })
      const actions = s.ingest(n('completed', {}, 'I', 'Done', '0193f000-0000-7000-8000-000000000009'))
      expect(actions.some(a => 'toast' in a)).toBe(true)
      expect(seen).toHaveLength(1)
      expect(s.lastSeenId).toBe('0193f000-0000-7000-8000-000000000009') // memory keeps the id
    } finally {
      restore()
    }
  })
  it('stage events are recorded per import, capped at 200', () => {
    const s = useEventsStore()
    for (let i = 0; i < 205; i++) {
      s.ingest(n('gyver_stage', { import_job_id: 'I', stage: 'split', phase: 'started' }, 'I', 't', `0193f000-0000-7000-8000-${(i + 1).toString().padStart(12, '0')}`))
    }
    expect(s.stageEvents('I')).toHaveLength(200)
    expect(s.stageEvents('J')).toEqual([])
  })
  it('stage events dedupe by notification id per import', () => {
    const s = useEventsStore()
    const id = '0193f000-0000-7000-8000-000000000021'
    const payload = { import_job_id: 'I', stage: 'split', phase: 'started' }
    const payloadJ = { import_job_id: 'J', stage: 'split', phase: 'started' }
    s.ingest(n('gyver_stage', payload, 'I', 't', id))
    s.ingest(n('gyver_stage', payload, 'I', 't', id))
    s.ingest(n('gyver_stage', payloadJ, 'J', 't', id))
    expect(s.stageEvents('I')).toEqual([payload])
    expect(s.stageEvents('J')).toEqual([payloadJ])
  })
  it('stage events are sorted by notification id regardless of arrival order', () => {
    const s = useEventsStore()
    const id = (i: number) => `0193f000-0000-7000-8000-${i.toString().padStart(12, '0')}`
    s.ingest(n('gyver_stage', { import_job_id: 'I', stage: 'chunk', phase: 'stopped' }, 'I', 't', id(3)))
    s.ingest(n('gyver_stage', { import_job_id: 'I', stage: 'profile', phase: 'started' }, 'I', 't', id(1)))
    s.ingest(n('gyver_stage', { import_job_id: 'I', stage: 'split', phase: 'started' }, 'I', 't', id(2)))
    expect(s.stageEvents('I').map(e => e.stage)).toEqual(['profile', 'split', 'chunk'])
  })
  it('the 200-event cap keeps the newest ids, not the latest arrivals', () => {
    const s = useEventsStore()
    const id = (i: number) => `0193f000-0000-7000-8000-${i.toString().padStart(12, '0')}`
    for (let i = 205; i >= 1; i--) {
      s.ingest(n('gyver_stage', { import_job_id: 'I', stage: 'split', phase: 'started', seq: i } as Record<string, unknown>, 'I', 't', id(i)))
    }
    const kept = s.stageEvents('I') as unknown as { seq: number }[]
    expect(kept).toHaveLength(200)
    expect(kept[0]?.seq).toBe(6)
    expect(kept.at(-1)?.seq).toBe(205)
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
    s.lastSeenId = 'abc' // a stored id: no inbox probe, the connect runs synchronously
    s.connect(u => { urls.push(u); return fakeEventSource() })
    s.connect(u => { urls.push(u); return fakeEventSource() })
    expect(urls).toHaveLength(1)
  })
  it('a second connect during the inbox probe is a no-op', async () => {
    const urls: string[] = []
    const s = useEventsStore()
    let release: () => void = () => {}
    const gate = new Promise<void>(resolve => { release = resolve })
    const gatedFetch: typeof fetch = async () => {
      await gate
      return { ok: true, json: async () => ({ items: [] }) } as unknown as Response
    }
    const first = s.connect(u => { urls.push(u); return fakeEventSource() }, gatedFetch)
    const second = s.connect(u => { urls.push(u); return fakeEventSource() }, gatedFetch)
    release()
    await Promise.all([first, second])
    expect(urls).toHaveLength(1)
  })
  it('connect seeds the last event id from the inbox on first visit', async () => {
    const urls: string[] = []
    const s = useEventsStore()
    const src = fakeEventSource()
    const seen: EventAction[][] = []
    s.onActions(actions => { seen.push(actions) })
    await s.connect(u => { urls.push(u); return src }, fetchInbox([{ id: '0193f000-0000-7000-8000-000000000009' }]))
    expect(urls[0]).toBe('http://localhost:8080/events?last_event_id=0193f000-0000-7000-8000-000000000009')
    expect(s.lastSeenId).toBe('0193f000-0000-7000-8000-000000000009')
    expect(localStorage.getItem('gyver.lastEventId')).toBe('0193f000-0000-7000-8000-000000000009')
    // What the server no longer replays would have toasted; an older frame
    // still arriving is hydration: no toast and no invalidation.
    src.emit('notification', { data: JSON.stringify(n('failed', {}, 'I', 'x', '0193f000-0000-7000-8000-000000000008').data), lastEventId: '0193f000-0000-7000-8000-000000000008' })
    expect(seen[0]?.some(a => 'toast' in a)).toBe(false)
    expect(seen[0]?.some(a => 'invalidate' in a)).toBe(false)
  })
  it('an empty inbox connects without the parameter', async () => {
    const urls: string[] = []
    const s = useEventsStore()
    await s.connect(u => { urls.push(u); return fakeEventSource() }, fetchInbox([]))
    expect(urls[0]).toBe('http://localhost:8080/events')
  })
  it('a failed inbox probe connects without the parameter', async () => {
    const urls: string[] = []
    const s = useEventsStore()
    await s.connect(u => { urls.push(u); return fakeEventSource() }, fetchRejects)
    expect(urls[0]).toBe('http://localhost:8080/events')
  })
  it('a non-2xx inbox probe connects without the parameter', async () => {
    const urls: string[] = []
    const s = useEventsStore()
    await s.connect(u => { urls.push(u); return fakeEventSource() }, fetchNotOk)
    expect(urls[0]).toBe('http://localhost:8080/events')
  })
  it('stream frames are ingested and drive the connection state', async () => {
    const s = useEventsStore()
    const src = fakeEventSource()
    const seen: EventAction[][] = []
    s.onActions(actions => { seen.push(actions) })
    await s.connect(() => src, fetchInbox([]))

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
  it('a replayed stream frame drops toasts and invalidations', () => {
    const s = useEventsStore(); s.lastSeenId = '0193f000-0000-7000-8000-000000000009'
    const src = fakeEventSource()
    const seen: EventAction[][] = []
    s.onActions(actions => { seen.push(actions) })
    s.connect(() => src)
    src.emit('notification', { data: JSON.stringify(n('failed', {}, 'I', 'x', '0193f000-0000-7000-8000-000000000004').data), lastEventId: '0193f000-0000-7000-8000-000000000004' })
    expect(seen[0]?.some(a => 'toast' in a)).toBe(false)
    expect(seen[0]?.some(a => 'invalidate' in a)).toBe(false)
  })
  it('a malformed frame is ignored without crashing the stream', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const s = useEventsStore()
    const src = fakeEventSource()
    await s.connect(() => src, fetchInbox([]))
    src.emit('notification', { data: 'not json' })
    src.emit('notification', { data: '{"kind":"completed"}' }) // no id
    src.emit('progress', { data: '{"counters":{}}' }) // no import_job_id
    src.emit('changed', { data: JSON.stringify({ resource: 'invoices' }) }) // valid
    expect(s.lastSeenId).toBeNull()
    expect(warn).toHaveBeenCalledTimes(1) // once, not once per bad frame
    warn.mockRestore()
  })
})
