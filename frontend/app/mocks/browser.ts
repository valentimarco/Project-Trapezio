import { bypass } from 'msw'
import { setupWorker } from 'msw/browser'
import { testDb } from './db'
import { createPassthroughHandlers } from './handlers/passthrough'

/**
 * The MSW browser worker with the pass-through handlers and the real
 * defaults: requests leave for the real API through `bypass` (the
 * worker ignores them), and the handlers read the live db. Task 7 adds
 * the billing handlers (invoices, runs, rules, templates, settings,
 * dashboard) to this worker.
 */
export const worker = setupWorker(...createPassthroughHandlers({
  realFetch: req => fetch(bypass(req)),
  db: testDb,
}))
