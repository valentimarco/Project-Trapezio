import { beforeEach, describe, expect, it } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useEventsStore } from '../../app/stores/events'
import type { GyverEvent } from '../../app/utils/eventRouting'
import type { WireNotification } from '../../app/utils/notificationKinds'

/**
 * `ingest(..., { history: true })` is the per-import stream's path: a
 * replay by definition, keeping invalidations and bookkeeping, dropping
 * toasts, and never touching the global last-seen cursor. The global stream
 * stays the only source of toasts and the only owner of the cursor.
 */

let seq = 0

function n(
  kind: WireNotification['kind'],
  payload: Record<string, unknown>,
  importId: string | null,
  id = `0193f000-0000-7000-8000-${(++seq).toString().padStart(12, '0')}`,
): GyverEvent {
  return {
    type: 'notification',
    id,
    data: { id, kind, import_job_id: importId, title: 't', payload, read_at: null, created_at: '2026-12-14T10:00:00Z' },
  }
}

/** EventSource stand-in: settable onopen/onerror, addEventListener, close. */
function fakeEventSource(): EventSource {
  return {
    onopen: null,
    onerror: null,
    addEventListener: () => {},
    close: () => {},
  } as unknown as EventSource
}

function fetchInbox(items: { id: string }[]): typeof fetch {
  return async () => ({ ok: true, json: async () => ({ items, total: items.length }) }) as unknown as Response
}

describe('useEventsStore history ingest', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    localStorage.clear()
  })

  it('drops toasts and invalidations, and leaves the cursor untouched', () => {
    const s = useEventsStore()
    const seen: boolean[] = []
    s.onEvent((_e, replay) => { seen.push(replay) })

    const actions = s.ingest(n('failed', {}, 'I', '0193f000-0000-7000-8000-000000000010'), { history: true })

    expect(actions.some(a => 'toast' in a)).toBe(false)
    expect(actions.some(a => 'invalidate' in a)).toBe(false)
    expect(seen).toEqual([true])
    expect(s.lastSeenId).toBeNull()
    expect(localStorage.getItem('gyver.lastEventId')).toBeNull()
  })

  it('still records stage events', () => {
    const s = useEventsStore()
    const payload = { import_job_id: 'I', stage: 'resolve', phase: 'stopped' }
    s.ingest(n('gyver_stage', payload, 'I', '0193f000-0000-7000-8000-000000000011'), { history: true })
    expect(s.stageEvents('I')).toEqual([payload])
  })

  it('still records clients_created', () => {
    const s = useEventsStore()
    s.ingest(
      n('clients_created', { import_job_id: 'I', client_ids: ['c1'], count: 1 }, 'I', '0193f000-0000-7000-8000-000000000012'),
      { history: true },
    )
    expect(s.clientsCreated('I')).toEqual({ client_ids: ['c1'], count: 1 })
  })

  it('a per-import replay does not disturb the global seeded cursor', async () => {
    const s = useEventsStore()
    s.ingest(n('failed', {}, 'I', '0193f000-0000-7000-8000-000000000013'), { history: true })
    expect(s.lastSeenId).toBeNull()

    const urls: string[] = []
    await s.connect(u => { urls.push(u); return fakeEventSource() }, fetchInbox([{ id: '0193f000-0000-7000-8000-000000000099' }]))
    expect(s.lastSeenId).toBe('0193f000-0000-7000-8000-000000000099')
    expect(urls[0]).toBe('http://localhost:8080/events?last_event_id=0193f000-0000-7000-8000-000000000099')

    // A later per-import replay (larger id) must not move the seeded cursor.
    s.ingest(n('failed', {}, 'I', '0193f000-0000-7000-8000-000000000500'), { history: true })
    expect(s.lastSeenId).toBe('0193f000-0000-7000-8000-000000000099')
  })

  it('history wins over live: no toast and no cursor move', () => {
    const s = useEventsStore()
    const actions = s.ingest(n('completed', {}, 'I', '0193f000-0000-7000-8000-000000000014'), { live: true, history: true })
    expect(actions.some(a => 'toast' in a)).toBe(false)
    expect(s.lastSeenId).toBeNull()
    expect(localStorage.getItem('gyver.lastEventId')).toBeNull()
  })

  it('live without history still behaves as before', () => {
    const s = useEventsStore()
    const actions = s.ingest(n('completed', {}, 'I', '0193f000-0000-7000-8000-000000000015'), { live: true })
    expect(actions.some(a => 'toast' in a)).toBe(true)
    expect(s.lastSeenId).toBeNull()
  })
})
