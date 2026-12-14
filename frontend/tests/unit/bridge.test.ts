import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import type { HttpHandler } from 'msw'
import { mockEmit, mockNotificationId, startBridge } from '../../app/mocks/bridge'
import { loadDb, resetDb, testDb } from '../../app/mocks/db'
import { createPassthroughHandlers } from '../../app/mocks/handlers/passthrough'
import { useEventsStore } from '../../app/stores/events'
import type { GyverEvent } from '../../app/utils/eventRouting'
import type { ImportJob, RuleSet } from '../../app/types'

const API = 'http://localhost:8080'
const t = '2026-12-13T10:00:00Z'
const IMP = '0193f100-0000-7000-8000-000000000001'
const IMP2 = '0193f100-0000-7000-8000-000000000002'
const RC1 = '0193f200-0000-7000-8000-000000000001'
const RC2 = '0193f200-0000-7000-8000-000000000002'
const RC3 = '0193f200-0000-7000-8000-000000000003'
const TPL = '00000000-0000-7000-8000-0000000000aa'

/** What the fake "real API" knows: completed imports and the clients they created. */
let completedImports: { id: string; clients: string[] }[] = [{ id: IMP, clients: [RC1, RC2] }]

/** A real `Import` with a report whose `created_entities.clients` are `ids`. */
function realImport(id: string, ids: string[]): ImportJob {
  return {
    id,
    upload_id: 'up-1',
    file_name: 'best.xlsx',
    file_ext: 'xlsx',
    file_size: 12345,
    status: 'completed',
    duplicate_of: null,
    total_rows: 100,
    processed_rows: 100,
    valid_rows: 90,
    needs_review_rows: 6,
    error_rows: 4,
    skipped_rows: 0,
    committed_records: 90,
    total_records: 90,
    done_chunks: 5,
    total_chunks: 5,
    error: null,
    report: {
      counts: { total_records: 90, committed_records: 90, blocked_records: 0, rows_not_ready: { needs_review: 6, error: 4, skipped: 0 } },
      not_imported: [],
      created_entities: { clients: ids, candidates: [], account_managers: [] },
      invoiced_amount_unknown: [],
      created_failed: [],
    },
    started_at: t,
    finished_at: t,
    created_at: t,
    updated_at: t,
  }
}

function json(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } })
}

/** The client body the worker returns in the browser: the bridge's plain fetch is intercepted too, so it sees the DECORATED body. */
function decoratedClient(id: string): Record<string, unknown> {
  return { id, name: `Client ${id}`, fee_percentage: '15.00', billing_config: {}, rules_configured: false, template_id: null, created_by_import_id: null, created_at: t, updated_at: t }
}

/** The "real API" as a plain fetch stand-in: imports list, import detail, client list, (decorated) client detail. */
const fakeFetch: typeof fetch = async (input) => {
  const url = new URL(typeof input === 'string' ? input : (input as Request).url)
  if (url.pathname === '/imports') return json({ items: completedImports.map(i => ({ id: i.id })), total: completedImports.length })
  const imp = /^\/imports\/([^/]+)$/.exec(url.pathname)
  if (imp) {
    const known = completedImports.find(i => i.id === imp[1])
    return known ? json(realImport(known.id, known.clients)) : json({ error: { code: 'not_found', message: imp[1] } }, 404)
  }
  if (url.pathname === '/clients') {
    return json({ items: [RC1, RC2].map(id => ({ id, name: `Client ${id}`, fee_percentage: '15.00', billing_config: {}, created_at: t, updated_at: t })), total: 2 })
  }
  const cli = /^\/clients\/([^/]+)$/.exec(url.pathname)
  if (cli) return json(decoratedClient(cli[1]))
  return json({ error: { code: 'not_found', message: url.pathname } }, 404)
}

/**
 * The pass-through handlers driven through msw's `handler.run()` (see
 * passthrough.test.ts for why setupServer cannot be used under bun):
 * lets these tests assert what the app is SERVED after the bridge ran.
 */
const handlers: HttpHandler[] = createPassthroughHandlers({ realFetch: fakeFetch as (req: Request) => Promise<Response>, db: testDb })

async function apiFetch(path: string, init?: RequestInit): Promise<Response> {
  const request = new Request(`${API}${path}`, init)
  for (const handler of handlers) {
    const result = await handler.run({ request, requestId: 'bridge-test' })
    if (result) return result.response
  }
  throw new Error(`[bridge.test] no mock handler matched ${request.method} ${request.url}`)
}

/** A real `completed` notification, as the SSE stream delivers it. */
function completedEvent(id: string, importId: string): GyverEvent {
  return {
    type: 'notification',
    id,
    data: { id, kind: 'completed', import_job_id: importId, title: 'Import completed', payload: {}, read_at: null, created_at: t },
  }
}

describe('clients_created bridge', () => {
  beforeEach(() => {
    localStorage.clear()
    setActivePinia(createPinia())
    resetDb()
    completedImports = [{ id: IMP, clients: [RC1, RC2] }]
  })

  it('creates exactly one clients_created notification from a completed import report', async () => {
    const events = useEventsStore()
    const seen: { type: GyverEvent['type']; replay: boolean }[] = []
    events.onEvent((e, replay) => { seen.push({ type: e.type, replay }) })

    await startBridge({ apiUrl: API, fetchFn: fakeFetch })

    const db = testDb()
    expect(db.processedImports).toEqual([IMP])
    const created = db.notifications.filter(n => n.kind === 'clients_created')
    expect(created).toHaveLength(1)
    const n = created[0]!
    expect(n.title).toBe('2 new clients need billing rules')
    expect(n.import_job_id).toBe(IMP)
    expect(n.payload).toEqual({ import_job_id: IMP, client_ids: [RC1, RC2], count: 2 })
    expect(n.id).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-8[0-9a-f]{3}-[0-9a-f]{12}$/) // UUIDv7-shaped: the store orders ids as strings
    expect(n.read_at).toBeNull()
    // the ids were copied from the real report onto overlay entries, with the real names
    expect(db.clients[RC1]).toMatchObject({ id: RC1, name: `Client ${RC1}`, created_by_import_id: IMP })
    expect(db.clients[RC2]).toMatchObject({ id: RC2, name: `Client ${RC2}`, created_by_import_id: IMP })
    // the start scan reached the store as history: heard once as a replay, never moving the persisted id
    expect(seen).toEqual([{ type: 'notification', replay: true }])
    expect(events.lastSeenId).toBeNull()
    expect(localStorage.getItem('gyver.lastEventId')).toBeNull()
    // and it survives a reload
    expect(loadDb().notifications.filter(n => n.kind === 'clients_created')).toHaveLength(1)
  })

  it('the start scan stores history notifications with zero toast actions', async () => {
    const IMP3 = '0193f100-0000-7000-8000-000000000003'
    completedImports = [
      { id: IMP, clients: [RC1] },
      { id: IMP2, clients: [RC2] },
      { id: IMP3, clients: [RC3] },
    ]
    const events = useEventsStore()
    const toastTitles: string[] = []
    events.onActions((actions) => {
      for (const action of actions) {
        if ('toast' in action) toastTitles.push(action.toast.title)
      }
    })

    await startBridge({ apiUrl: API, fetchFn: fakeFetch })

    expect(testDb().notifications.filter(n => n.kind === 'clients_created')).toHaveLength(3)
    expect(toastTitles).toEqual([])
    expect(events.lastSeenId).toBeNull()
    expect(localStorage.getItem('gyver.lastEventId')).toBeNull()
  })

  it('a live real completed event still surfaces one clients_created toast', async () => {
    completedImports = []
    const events = useEventsStore()
    const toastTitles: string[] = []
    events.onActions((actions) => {
      for (const action of actions) {
        if ('toast' in action) toastTitles.push(action.toast.title)
      }
    })
    await startBridge({ apiUrl: API, fetchFn: fakeFetch })

    completedImports = [{ id: IMP2, clients: [RC3] }]
    events.ingest(completedEvent('0193f000-0000-7000-8000-000000000009', IMP2))
    await vi.waitFor(() => {
      expect(testDb().processedImports).toEqual([IMP2])
    })
    expect(toastTitles.filter(title => title.includes('needs billing rules'))).toEqual(['1 new client needs billing rules'])
  })

  it('a second run does not duplicate the notification', async () => {
    await startBridge({ apiUrl: API, fetchFn: fakeFetch })
    await startBridge({ apiUrl: API, fetchFn: fakeFetch })
    expect(testDb().notifications.filter(n => n.kind === 'clients_created')).toHaveLength(1)
    expect(loadDb().processedImports).toEqual([IMP])
  })

  it('an import with no created clients is only marked processed', async () => {
    completedImports = [{ id: IMP, clients: [] }]
    await startBridge({ apiUrl: API, fetchFn: fakeFetch })
    const db = testDb()
    expect(db.processedImports).toEqual([IMP])
    expect(db.notifications).toEqual([])
  })

  it('a live real completed notification bridges its import', async () => {
    completedImports = [] // the start scan finds nothing
    const events = useEventsStore()
    await startBridge({ apiUrl: API, fetchFn: fakeFetch })
    expect(testDb().processedImports).toEqual([])

    completedImports = [{ id: IMP2, clients: [RC3] }]
    events.ingest(completedEvent('0193f000-0000-7000-8000-000000000009', IMP2))
    await vi.waitFor(() => {
      expect(testDb().processedImports).toEqual([IMP2])
    })
    const created = testDb().notifications.filter(n => n.kind === 'clients_created')
    expect(created).toHaveLength(1)
    expect(created[0]!.payload).toEqual({ import_job_id: IMP2, client_ids: [RC3], count: 1 })
  })

  it('a replayed completed notification is ignored (the start scan owns the backlog)', async () => {
    const events = useEventsStore()
    events.lastSeenId = '0193f000-0000-7000-8000-000000000099' // everything with a lower id is a replay
    await startBridge({ apiUrl: API, fetchFn: fakeFetch }) // the scan handles the backlog: IMP
    expect(testDb().processedImports).toEqual([IMP])

    completedImports = [{ id: IMP, clients: [RC1, RC2] }, { id: IMP2, clients: [RC3] }]
    vi.useFakeTimers()
    try {
      events.ingest(completedEvent('0193f000-0000-7000-8000-000000000004', IMP2)) // replayed: below the stored id
      await vi.advanceTimersByTimeAsync(25)
    } finally {
      vi.useRealTimers()
    }
    expect(testDb().processedImports).toEqual([IMP]) // IMP2 untouched
    expect(testDb().notifications.filter(n => n.kind === 'clients_created')).toHaveLength(1) // still only IMP's
  })

  it('mockEmit stores the notification even without an installed pinia', () => {
    setActivePinia(null as never)
    const before = testDb().notifications.length
    mockEmit(completedEvent(mockNotificationId(), IMP)) // any notification shape: the store side is what may fail
    expect(testDb().notifications.length).toBe(before + 1)
    setActivePinia(createPinia())
  })

  it('a bridge overlay built from a decorated body never shadows db.rules (the rules save wins)', async () => {
    // fakeFetch serves client bodies that are already DECORATED — what the
    // worker returns to the bridge's plain fetch in the browser. The overlay
    // must not freeze those copied values: db.rules stays the source of truth.
    await startBridge({ apiUrl: API, fetchFn: fakeFetch })

    // the overlay owns created_by_import_id, on the stored entry and the served client
    expect(testDb().clients[RC1]!.created_by_import_id).toBe(IMP)
    let served = await (await apiFetch(`/clients/${RC1}`)).json() as Record<string, unknown>
    expect(served).toMatchObject({ id: RC1, created_by_import_id: IMP, rules_configured: false, template_id: null })

    // ?rules_missing=true: Acme plus the two unconfigured real clients
    let missing = await (await apiFetch('/clients?rules_missing=true&limit=50&offset=0')).json() as { total: number }
    expect(missing.total).toBe(3)

    // a rules save (Task 7's rules PUT) writes db.rules — and only that
    testDb().rules[RC1] = { client_id: RC1, configured: true, template_id: TPL, rules: [], updated_at: t } satisfies RuleSet

    served = await (await apiFetch(`/clients/${RC1}`)).json() as Record<string, unknown>
    expect(served).toMatchObject({ id: RC1, rules_configured: true, template_id: TPL, created_by_import_id: IMP })

    missing = await (await apiFetch('/clients?rules_missing=true&limit=50&offset=0')).json() as { total: number }
    expect(missing.total).toBe(2) // dropped by one
  })
})
