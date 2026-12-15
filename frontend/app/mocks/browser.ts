import { bypass, http, passthrough, type HttpHandler } from 'msw'
import { testDb } from './db'
import type { MockDeps } from './db'
import { createBillingRunsHandlers, resumeBillingRun } from './handlers/billingRuns'
import { createDashboardHandlers } from './handlers/dashboard'
import { createInvoiceHandlers } from './handlers/invoices'
import { createPassthroughHandlers } from './handlers/passthrough'
import { createReportHandlers } from './handlers/reports'
import { createRulesHandlers } from './handlers/rules'
import { createSettingsHandlers } from './handlers/settings'
import { createTemplatesHandlers } from './handlers/templates'

/**
 * The MSW browser worker with every billing fake plus the pass-through
 * handlers. Requests leave for the real API through `bypass` (the
 * worker ignores them), and the handlers read the live db.
 *
 * The handler list starts with one same-origin guard. The fake paths are
 * host-agnostic patterns, so they also match the app's own page URLs: a
 * reload or an address-bar visit in a tab the worker controls carries the
 * page's `clientId`, and the mock would answer with JSON (or relay the HTML
 * request to the real API). The guard turns every request whose origin is
 * the page's — and is not the API's — into a `passthrough()`, so only the
 * real API origin is ever mocked. The API is cross-origin by contract; if
 * `apiUrl` is ever set to the app's own origin the guard stands down, so the
 * mocks keep working there.
 */

/** Lets the app's own origin through to the network untouched; the API origin falls through to the mocks. */
export function createSameOriginPassthrough(pageOrigin: string, apiOrigin: string): HttpHandler {
  return http.all('*', ({ request }) => {
    const origin = new URL(request.url).origin
    return origin === pageOrigin && origin !== apiOrigin ? passthrough() : undefined
  })
}

/** Every mock handler, in order, with the same-origin guard first. */
export function buildHandlers(deps: MockDeps, pageOrigin: string, apiOrigin: string): HttpHandler[] {
  return [
    createSameOriginPassthrough(pageOrigin, apiOrigin),
    ...createDashboardHandlers(deps),
    ...createSettingsHandlers(deps),
    ...createRulesHandlers(deps),
    ...createTemplatesHandlers(deps),
    ...createBillingRunsHandlers(deps),
    ...createInvoiceHandlers(deps),
    ...createReportHandlers(deps),
    ...createPassthroughHandlers(deps),
  ]
}

/** The browser worker: `msw/browser` is imported lazily so the handler list above stays importable in Node tests. */
export async function createMockWorker(apiUrl: string) {
  const { setupWorker } = await import('msw/browser')
  const deps: MockDeps = {
    realFetch: (req: Request) => fetch(bypass(req)),
    db: testDb,
  }
  // A run the previous page left queued/running continues its scripted replay.
  resumeBillingRun(deps)
  return setupWorker(...buildHandlers(deps, location.origin, new URL(apiUrl).origin))
}
