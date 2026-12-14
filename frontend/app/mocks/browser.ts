import { bypass } from 'msw'
import { setupWorker } from 'msw/browser'
import { testDb } from './db'
import { createBillingRunsHandlers } from './handlers/billingRuns'
import { createDashboardHandlers } from './handlers/dashboard'
import { createInvoiceHandlers } from './handlers/invoices'
import { createPassthroughHandlers } from './handlers/passthrough'
import { createRulesHandlers } from './handlers/rules'
import { createSettingsHandlers } from './handlers/settings'
import { createTemplatesHandlers } from './handlers/templates'

/**
 * The MSW browser worker with every billing fake plus the pass-through
 * handlers. Requests leave for the real API through `bypass` (the
 * worker ignores them), and the handlers read the live db.
 */
const deps = {
  realFetch: (req: Request) => fetch(bypass(req)),
  db: testDb,
}

export const worker = setupWorker(
  ...createDashboardHandlers(deps),
  ...createSettingsHandlers(deps),
  ...createRulesHandlers(deps),
  ...createTemplatesHandlers(deps),
  ...createBillingRunsHandlers(deps),
  ...createInvoiceHandlers(deps),
  ...createPassthroughHandlers(deps),
)
