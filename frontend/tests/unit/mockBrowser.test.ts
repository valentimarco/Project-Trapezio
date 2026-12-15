import { beforeEach, describe, expect, it } from 'vitest'
import { getResponse, isPassthroughResponse } from 'msw'
import { buildHandlers } from '../../app/mocks/browser'
import { resetDb, testDb } from '../../app/mocks/db'

/**
 * The worker's first handler must let the app's own origin through.
 *
 * The fake paths are host-agnostic, so without the guard a reload (or an
 * address-bar visit) of `/invoices`, `/clients`, `/settings`, … in a tab the
 * worker controls is answered by the mock — JSON instead of the app shell, or
 * an HTML request relayed to the real API. The guard is the first handler and
 * passes through every page-origin request that is not the API's origin.
 *
 * Node-only: the real handler list `browser.ts` assembles runs through msw's
 * `getResponse`, exactly as the worker's dispatcher would.
 */

const PAGE = 'http://localhost:3000'
const API = 'http://localhost:8080'

/** The "real API" stand-in: an empty clients list, 404 for everything else. */
async function fakeReal(req: Request): Promise<Response> {
  const url = new URL(req.url)
  if (url.pathname === '/clients') {
    return new Response(JSON.stringify({ items: [], total: 0 }), {
      status: 200,
      headers: { 'content-type': 'application/json' },
    })
  }
  return new Response(JSON.stringify({ error: { code: 'not_found', message: 'no real handler' } }), {
    status: 404,
    headers: { 'content-type': 'application/json' },
  })
}

const deps = { realFetch: fakeReal, db: testDb }
const handlers = buildHandlers(deps, PAGE, API)

const PAGE_PATHS = [
  '/invoices',
  '/clients',
  '/clients/abc',
  '/invoices/abc',
  '/settings',
  '/dashboard',
  '/billing-runs',
]

/** A browser navigation/reload of an app page: same-origin, `accept: text/html`. */
function pageRequest(path: string, origin = PAGE): Request {
  return new Request(`${origin}${path}`, { headers: { accept: 'text/html' } })
}

async function responseFor(path: string, origin = PAGE): Promise<Response | undefined> {
  return getResponse(handlers, pageRequest(path, origin))
}

beforeEach(() => {
  localStorage.clear()
  resetDb()
})

describe('buildHandlers', () => {
  it('registers the same-origin passthrough first', async () => {
    expect(handlers[0]).toBeDefined()
    // `http.all` uses the method catch-all regexp.
    expect(String(handlers[0]!.info.method)).toBe(String(/.+/))

    const pageResult = await handlers[0]!.run({ request: pageRequest('/invoices'), requestId: 'first-handler' })
    expect(isPassthroughResponse(pageResult!.response)).toBe(true)

    const apiResult = await handlers[0]!.run({ request: pageRequest('/invoices', API), requestId: 'first-handler-api' })
    expect(apiResult?.response).toBeUndefined()
  })

  it('passes app page URLs through untouched', async () => {
    for (const path of PAGE_PATHS) {
      const response = await responseFor(path)
      expect(response, path).toBeDefined()
      expect(isPassthroughResponse(response!), path).toBe(true)
    }
  })

  it('still mocks the same paths on the API origin', async () => {
    for (const path of PAGE_PATHS) {
      const response = await responseFor(path, API)
      expect(response, path).toBeDefined()
      expect(isPassthroughResponse(response!), path).toBe(false)
    }

    const invoices = await responseFor('/invoices', API)
    const body = await invoices!.json() as { items?: unknown[]; total?: number }
    expect(Array.isArray(body.items)).toBe(true)
    expect(body.total).toBeGreaterThan(0)

    const clients = await responseFor('/clients', API)
    const clientList = await clients!.json() as { total?: number }
    expect(clientList.total).toBeGreaterThan(0)
  })

  it('stands down when the API shares the app origin', async () => {
    const sameOrigin = buildHandlers(deps, PAGE, PAGE)
    const response = await getResponse(sameOrigin, pageRequest('/invoices'))
    expect(response).toBeDefined()
    expect(isPassthroughResponse(response!)).toBe(false)
    const body = await response!.json() as { items?: unknown[] }
    expect(Array.isArray(body.items)).toBe(true)
  })
})
