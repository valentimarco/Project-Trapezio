import { beforeEach, describe, expect, it } from 'vitest'
import type { HttpHandler } from 'msw'
import { createPassthroughHandlers } from '../../app/mocks/handlers/passthrough'
import { loadDb, resetDb, testDb } from '../../app/mocks/db'
import { fixtureClients } from '../../app/mocks/fixtures/clients'
import { mswFetch } from './helpers/mswFetch'
import type { Notification, Placement } from '../../app/types'

const API = 'http://localhost:8080'
const t = '2026-12-13T10:00:00Z'

/**
 * Why the tests below call `fetch` through msw's `handler.run()` instead
 * of `setupServer`: the pinned runner is `oven/bun:1 bun run test`, and
 * msw/node's network patching does not take under bun (its `fetch` and
 * `node:http` are native; a probe with a catch-all handler still reached
 * the real network with ECONNREFUSED, under both the nuxt and the plain
 * node vitest environments). `handler.run` is the same entry msw's
 * interceptors call — matching, params and resolver execution included —
 * so these tests exercise the real handlers end to end; only the
 * bun-incompatible patch layer is skipped, and in the browser that layer
 * is the service worker anyway.
 */

/** Every call the mock made against the "real API". */
const calls: { method: string; path: string }[] = []

/**
 * The "real API" stand-in: serves the test's `real({...})` path → JSON
 * map (404 for unknown paths), exactly as the ruling describes.
 */
let realMap: Record<string, unknown> = {}

function real(map: Record<string, unknown>) {
  realMap = map
}

const fakeReal = async (req: Request): Promise<Response> => {
  const url = new URL(req.url)
  calls.push({ method: req.method, path: url.pathname })
  const value = realMap[url.pathname]
  if (typeof value === 'function') {
    const served = (value as (u: URL) => unknown)(url)
    // A function may serve a full Response (a real status with a body) or a JSON body (200).
    return served instanceof Response ? served : json(served)
  }
  if (value === undefined) return json({ error: { code: 'not_found', message: `no real handler for ${req.method} ${url.pathname}` } }, 404)
  return json(value)
}

function json(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } })
}

const handlers: HttpHandler[] = createPassthroughHandlers({ realFetch: fakeReal, db: testDb })

/**
 * Dispatches to the first matching mock handler, like msw's network
 * layer — the shared `mswFetch` helper (see its file, and the note in
 * passthrough.test's header, for why `setupServer` cannot be used under
 * the bun runner). Shadows the global `fetch`: the test bodies read
 * `fetch(...)` verbatim.
 */
const fetch = (input: string, init?: RequestInit) => mswFetch(handlers, input, init)

/** openapi.yaml's `Client` — what the real API serves, without the billing fields. */
type RealClient = { id: string; name: string; fee_percentage: string; billing_config: Record<string, unknown>; created_at: string; updated_at: string }

function realClient(id: string): RealClient {
  return { id, name: `Real Co ${id}`, fee_percentage: '15.00', billing_config: {}, created_at: t, updated_at: t }
}

/** `n` real clients, served as a server-side page honouring limit/offset. */
function pagesOf(n: number): (u: URL) => { items: RealClient[]; total: number } {
  return (u: URL) => {
    const limit = Math.min(Number(u.searchParams.get('limit') ?? '50'), 200)
    const offset = Number(u.searchParams.get('offset') ?? '0')
    const all = Array.from({ length: n }, (_, i) => realClient(`r${String(i + 1).padStart(3, '0')}`))
    return { items: all.slice(offset, offset + limit), total: n }
  }
}

function note(id: string, created_at: string): Notification {
  return { id, kind: 'completed', import_job_id: null, title: `Real import ${id}`, payload: {}, read_at: null, created_at }
}

function placement(id: string, refs: { client_id: string; candidate_id: string; account_manager_id: string }): Placement {
  return { id, ...refs, signed_at: '2026-02-15', start_date: '2026-03-01', end_date: null, ral: '35000.00', fee_percentage: '15.00', created_at: t, updated_at: t }
}

describe('passthrough handlers', () => {
  beforeEach(() => {
    localStorage.clear()
    resetDb()
    realMap = {}
    calls.length = 0
  })

  it('the handlers cover the pass-through surface of the contract', () => {
    expect(handlers.map(h => `${String(h.info.method)} ${String(h.info.path)}`)).toEqual([
      'GET */clients',
      'GET */clients/:id',
      'PUT */clients/:id',
      'DELETE */clients/:id',
      'GET */placements',
      'POST */placements',
      'GET */notifications',
      'POST */notifications/read-all',
      'POST */notifications/:id/read',
      'OPTIONS */clients',
      'OPTIONS */clients/:id',
      'OPTIONS */placements',
      'OPTIONS */notifications',
      'OPTIONS */notifications/read-all',
      'OPTIONS */notifications/:id/read',
    ])
  })

  it('mocked responses carry CORS headers (the app calls the API cross-origin)', async () => {
    real({ '/clients': { items: [], total: 0 } })
    const res = await fetch(`${API}/clients?limit=50&offset=0`)
    expect(res.headers.get('access-control-allow-origin')).toBe('*') // no Origin header on a plain fetch
    expect(res.headers.get('vary')).toBe('Origin')
    const pre = await fetch(`${API}/clients`, {
      method: 'OPTIONS',
      headers: { origin: 'http://localhost:3000', 'access-control-request-method': 'PUT', 'access-control-request-headers': 'content-type' },
    })
    expect(pre.status).toBe(204)
    expect(pre.headers.get('access-control-allow-origin')).toBe('http://localhost:3000')
    expect(pre.headers.get('access-control-allow-methods')).toContain('PUT')
    expect(pre.headers.get('access-control-allow-headers')).toBe('content-type')
  })

  it('GET /clients merges fixture clients and decorates rules state', async () => {
    real({ '/clients': { items: [{ id: 'r1', name: 'Real Co', fee_percentage: '15.00', billing_config: {}, created_at: t, updated_at: t }], total: 1 } })
    const body = await (await fetch(`${API}/clients?limit=50&offset=0`)).json() as { total: number; items: { id: string }[] }
    expect(body.total).toBe(1 + fixtureClients.length)
    expect(body.items.find((c: any) => c.id === 'r1')).toMatchObject({ rules_configured: false, template_id: null, created_by_import_id: null })
  })

  it('rules_missing=true filters across all real pages', async () => {
    real({ '/clients': pagesOf(250) }) // 250 real clients, none configured
    const body = await (await fetch(`${API}/clients?rules_missing=true&limit=50&offset=200`)).json() as { total: number; items: unknown[] }
    expect(body.total).toBe(250 + fixtureClients.filter(c => !c.rules_configured).length)
    expect(body.items).toHaveLength(50)
  })

  it('GET /notifications merges mock notifications newest first', async () => {
    real({ '/notifications': { items: [note('r1', '2026-12-13T10:00:00Z'), note('r2', '2026-12-13T08:00:00Z')], total: 2 } })
    testDb().notifications = [note('m1', '2026-12-13T09:00:00Z')]
    const body = await (await fetch(`${API}/notifications`)).json() as { total: number; items: { id: string }[] }
    expect(body.total).toBe(3)
    expect(body.items.map((n: any) => n.id)).toEqual(['r1', 'm1', 'r2'])
  })

  it('GET /placements adds names', async () => {
    real({ '/placements': { items: [placement('p1', { client_id: 'c1', candidate_id: 'k1', account_manager_id: 'a1' })], total: 1 },
      '/clients/c1': { id: 'c1', name: 'Acme' }, '/candidates/k1': { id: 'k1', first_name: 'Mario', last_name: 'Rossi' }, '/account-managers/a1': { id: 'a1', name: 'Silvia Guidi' } })
    const body = await (await fetch(`${API}/placements?client_id=c1`)).json() as { items: Record<string, unknown>[] }
    expect(body.items[0]).toMatchObject({ client_name: 'Acme', candidate_name: 'Mario Rossi', account_manager_name: 'Silvia Guidi' })
  })

  it('POST /placements refuses a fixture client with a clear client_id error and never calls the real API', async () => {
    const body = JSON.stringify({
      client_id: fixtureClients[0]!.id,
      candidate_id: '01a27005-f44e-7c9b-b5fd-f900cf5d84a1',
      account_manager_id: '01a27005-f45f-765f-8636-78d8b4130059',
      role: 'Dev',
      signed_at: '2026-12-01',
      ral: '52000.00',
    })
    const res = await fetch(`${API}/placements`, { method: 'POST', headers: { 'content-type': 'application/json' }, body })
    expect(res.status).toBe(422)
    const err = await res.json() as { error: { code: string; details: { field: string; message: string }[] } }
    expect(err.error.details[0]).toMatchObject({ field: 'client_id' })
    expect(err.error.details[0]!.message).toMatch(/demo client/i)
    expect(calls.filter(c => c.method === 'POST')).toHaveLength(0)
  })

  it('POST /placements for a real client is forwarded to the real API', async () => {
    real({
      '/placements': (u: URL) => u.searchParams.has('limit')
        ? { items: [], total: 0 }
        : json(placement('p9', { client_id: 'c1', candidate_id: 'k1', account_manager_id: 'a1' }), 201),
    })
    const res = await fetch(`${API}/placements`, {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ client_id: 'c1', candidate_id: 'k1', account_manager_id: 'a1', role: 'Dev', signed_at: '2026-12-01', ral: '1000.00' }),
    })
    expect(res.status).toBe(201)
    expect(calls.some(c => c.method === 'POST' && c.path === '/placements')).toBe(true)
  })

  it('GET /clients/:id serves fixture ids from the db and decorates real ones', async () => {
    const fixtureId = fixtureClients[0]!.id
    const fixtureBody = await (await fetch(`${API}/clients/${fixtureId}`)).json() as { id: string; rules_configured: boolean }
    expect(fixtureBody.id).toBe(fixtureId)
    expect(fixtureBody.rules_configured).toBe(false)

    real({ '/clients/r1': realClient('r1') })
    const realBody = await (await fetch(`${API}/clients/r1`)).json() as { name: string; rules_configured: boolean; template_id: string | null }
    expect(realBody.name).toBe('Real Co r1')
    expect(realBody.rules_configured).toBe(false)
    expect(realBody.template_id).toBeNull()
  })

  it('a real 404 for an unknown client is relayed as-is', async () => {
    const res = await fetch(`${API}/clients/zzz`)
    expect(res.status).toBe(404)
  })

  it('PUT on a real client passes through and decorates the response', async () => {
    real({ '/clients/r1': realClient('r1') })
    const res = await fetch(`${API}/clients/r1`, {
      method: 'PUT',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ name: 'Real Co renamed', fee_percentage: '16.00' }),
    })
    expect(res.status).toBe(200)
    const body = await res.json() as { rules_configured: boolean; created_by_import_id: string | null }
    expect(body.rules_configured).toBe(false)
    expect(body.created_by_import_id).toBeNull()
    expect(calls.some(c => c.method === 'PUT' && c.path === '/clients/r1')).toBe(true)
  })

  it('PUT on a fixture client edits the db entry and persists it', async () => {
    const fixtureId = fixtureClients[1]!.id
    const res = await fetch(`${API}/clients/${fixtureId}`, {
      method: 'PUT',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ name: 'Beta Srl Renamed', fee_percentage: '16.00' }),
    })
    expect(res.status).toBe(200)
    const body = await res.json() as { name: string; fee_percentage: string; rules_configured: boolean }
    expect(body.name).toBe('Beta Srl Renamed')
    expect(body.fee_percentage).toBe('16.00')
    expect(body.rules_configured).toBe(true)
    expect(loadDb().clients[fixtureId]!.name).toBe('Beta Srl Renamed')
  })

  it('DELETE on a fixture client answers 409 in_use with the invoice count', async () => {
    const fixtureId = fixtureClients[1]!.id // Beta: one scripted invoice references it
    const res = await fetch(`${API}/clients/${fixtureId}`, { method: 'DELETE' })
    expect(res.status).toBe(409)
    const body = await res.json() as { error: { code: string; details: { resource: string; count: number }[] } }
    expect(body.error.code).toBe('in_use')
    expect(body.error.details).toEqual([{ resource: 'invoices', count: 1 }])
  })

  it('read-one on a mock id marks it read without touching the real API', async () => {
    testDb().notifications = [note('m1', '2026-12-13T09:00:00Z')]
    const res = await fetch(`${API}/notifications/m1/read`, { method: 'POST' })
    expect(res.status).toBe(204)
    expect(testDb().notifications[0]!.read_at).toBeTruthy()
    expect(calls.filter(c => c.path === '/notifications/m1/read')).toHaveLength(0)
  })

  it('read-one on a real id passes through', async () => {
    const res = await fetch(`${API}/notifications/r9/read`, { method: 'POST' })
    expect(res.status).toBe(404) // fakeReal has no handler for it: relayed as-is
    expect(calls.some(c => c.method === 'POST' && c.path === '/notifications/r9/read')).toBe(true)
  })

  it('read-all marks the mock ones and POSTs read for each real unread one', async () => {
    real({ '/notifications': { items: [note('r1', t), note('r2', t)], total: 2 } })
    testDb().notifications = [note('m1', t)]
    const res = await fetch(`${API}/notifications/read-all`, { method: 'POST' })
    expect(res.status).toBe(204)
    expect(testDb().notifications[0]!.read_at).toBeTruthy()
    expect(calls.filter(c => c.method === 'POST' && c.path === '/notifications/r1/read')).toHaveLength(1)
    expect(calls.filter(c => c.method === 'POST' && c.path === '/notifications/r2/read')).toHaveLength(1)
  })

  it('relayed real responses keep status and body and gain the CORS the app needs', async () => {
    // The app calls the API cross-origin: a real response handed to the
    // worker's respondWith goes through the Fetch spec's CORS check, and
    // the raw fetch's headers never expose Access-Control-Allow-Origin to
    // the page — so the relay must rebuild the response with CORS itself.
    const origin = { origin: 'http://localhost:3000' }

    // a relayed real 404
    const notFound = await fetch(`${API}/clients/zzz`, { headers: origin })
    expect(notFound.status).toBe(404)
    expect(notFound.headers.get('access-control-allow-origin')).toBe('http://localhost:3000')
    expect(((await notFound.json()) as { error: { code: string } }).error.code).toBe('not_found')

    // a relayed real 409 with its error body intact
    real({ '/clients/r409': () => json({ error: { code: 'in_use', message: 'referenced', details: [{ resource: 'placements', count: 2 }] } }, 409) })
    const refused = await fetch(`${API}/clients/r409`, { method: 'DELETE', headers: origin })
    expect(refused.status).toBe(409)
    expect(refused.headers.get('access-control-allow-origin')).toBe('http://localhost:3000')
    expect(await refused.json()).toEqual({ error: { code: 'in_use', message: 'referenced', details: [{ resource: 'placements', count: 2 }] } })

    // a relayed real 204 without a body (a successful DELETE, a marked read)
    real({ '/clients/r204': () => new Response(null, { status: 204 }) })
    const deleted = await fetch(`${API}/clients/r204`, { method: 'DELETE', headers: origin })
    expect(deleted.status).toBe(204)
    expect(deleted.headers.get('access-control-allow-origin')).toBe('http://localhost:3000')
    expect(await deleted.text()).toBe('')

    real({ '/notifications/r204/read': () => new Response(null, { status: 204 }) })
    const read = await fetch(`${API}/notifications/r204/read`, { method: 'POST', headers: origin })
    expect(read.status).toBe(204)
    expect(read.headers.get('access-control-allow-origin')).toBe('http://localhost:3000')
  })

  it('a rules save flips a real client the bridge has an overlay for (db.rules is the source of truth)', async () => {
    // The bridge created an overlay for RC1 in bridge.test's flow; here the
    // same situation is staged directly: overlay present, no rules entry.
    testDb().clients['rc-ov'] = { id: 'rc-ov', name: 'Real Co', fee_percentage: '15.00', billing_config: {}, rules_configured: false, template_id: 'tpl-stale', created_by_import_id: 'imp-x', created_at: t, updated_at: t }
    real({
      '/clients': { items: [{ id: 'rc-ov', name: 'Real Co', fee_percentage: '15.00', billing_config: {}, created_at: t, updated_at: t }], total: 1 },
      '/clients/rc-ov': { id: 'rc-ov', name: 'Real Co', fee_percentage: '15.00', billing_config: {}, created_at: t, updated_at: t },
    })

    let body = await (await fetch(`${API}/clients/rc-ov`)).json() as Record<string, unknown>
    expect(body.rules_configured).toBe(false) // no rules entry yet, whatever the overlay says
    expect(body.template_id).toBeNull() // the overlay's stale 'tpl-stale' is not consulted

    testDb().rules['rc-ov'] = { client_id: 'rc-ov', configured: true, template_id: 'tpl-9', rules: [], updated_at: t }
    body = await (await fetch(`${API}/clients/rc-ov`)).json() as Record<string, unknown>
    expect(body).toMatchObject({ rules_configured: true, template_id: 'tpl-9', created_by_import_id: 'imp-x' })

    let missing = await (await fetch(`${API}/clients?rules_missing=true&limit=50&offset=0`)).json() as { total: number }
    expect(missing.total).toBe(1) // Acme only: rc-ov is configured now
    testDb().rules['rc-ov']!.configured = false
    missing = await (await fetch(`${API}/clients?rules_missing=true&limit=50&offset=0`)).json() as { total: number }
    expect(missing.total).toBe(2) // and it drops out again when the rules say so
  })

  it('placement names are joined once per id and cached', async () => {
    real({ '/placements': { items: [placement('p2', { client_id: 'c2', candidate_id: 'k2', account_manager_id: 'a2' })], total: 1 },
      '/clients/c2': { id: 'c2', name: 'Delta Spa' }, '/candidates/k2': { id: 'k2', first_name: 'Anna', last_name: 'Bianchi' }, '/account-managers/a2': { id: 'a2', name: 'Luca Verdi' } })
    await (await fetch(`${API}/placements?client_id=c2`)).json()
    expect(calls.filter(c => c.path === '/clients/c2')).toHaveLength(1)
    await (await fetch(`${API}/placements?client_id=c2`)).json()
    expect(calls.filter(c => c.path === '/clients/c2')).toHaveLength(1) // cached: no refetch
    expect(calls.filter(c => c.path === '/candidates/k2')).toHaveLength(1)
    expect(calls.filter(c => c.path === '/account-managers/a2')).toHaveLength(1)
  })
})
