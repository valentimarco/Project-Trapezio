import { HttpResponse, http } from 'msw'
import type { HttpHandler } from 'msw'
import { fixtureClients } from '../fixtures/clients'
import type { MockDeps } from '../db'
import type { Dashboard } from '~/types'
import { corsHeaders, fetchDecoratedRealClients, preflight } from './passthrough'

/**
 * The dashboard fake. The invoice counters are counts over the
 * scenario fixtures (counting literals, deriving nothing); the two
 * money totals are the ruling's fixed strings. The import counters are
 * copied from the real API's list totals; the real part of
 * `clients_rules_missing` is counted over every real client decorated
 * with `db.rules` — the same way the Clients page's `rules_missing`
 * filter counts (the real API has no such filter), so the two numbers
 * agree by construction. Everything degrades to the fixture-only view
 * when the real API cannot be reached (the whole point of the flag is
 * that billing pages work backend-down).
 *
 * The real API has no "running" filter either, so `imports_running`
 * reads one filtered total per in-flight status, in parallel — a
 * contract gap the backend should one day close with a single
 * `?running=true`.
 */
const RUNNING_STATUSES = ['profiling', 'splitting', 'processing', 'resolving', 'diffing', 'commit_queued', 'committing'] as const

/** A real list total, or 0 when the call fails or answers anything but a total. */
async function realTotal(deps: MockDeps, origin: string, path: string): Promise<number> {
  try {
    const res = await deps.realFetch(new Request(new URL(path, origin).toString()))
    if (!res.ok) return 0
    const body = await res.json() as { total?: unknown }
    return typeof body.total === 'number' ? body.total : 0
  } catch {
    return 0
  }
}

export function createDashboardHandlers(deps: MockDeps): HttpHandler[] {
  return [
    http.get('*/dashboard', async ({ request }) => {
      const db = deps.db()
      const origin = new URL(request.url).origin

      const all = Object.values(db.scenarios).map(s => s.current)
      const [importsNeedsAction, importsRunning, realClients] = await Promise.all([
        realTotal(deps, origin, '/imports?needs_action=true&limit=1'),
        Promise.all(RUNNING_STATUSES.map(s => realTotal(deps, origin, `/imports?status=${s}&limit=1`))).then(totals => totals.reduce((a, b) => a + b, 0)),
        fetchDecoratedRealClients(deps, origin),
      ])

      // Same two halves the Clients page's rules_missing filter adds up:
      // the real clients not configured per db.rules (the real API cannot
      // filter this — every page must be seen), plus the fixture ones.
      const realRulesMissing = realClients === null ? 0 : realClients.filter(c => !c.rules_configured).length
      const dashboard: Dashboard = {
        imports_needs_action: importsNeedsAction,
        imports_running: importsRunning,
        clients_rules_missing: realRulesMissing + fixtureClients.filter(c => !db.rules[c.id]?.configured).length,
        invoices: {
          blocked: all.filter(i => i.status === 'blocked').length,
          ready_for_review: all.filter(i => i.status === 'ready_for_review').length,
          issued_unpaid: all.filter(i => i.status === 'issued').length,
          overdue: all.filter(i => i.overdue).length,
          send_failed: all.filter(i => i.delivery.status === 'failed').length,
          unpaid_total: '42100.00',
          overdue_total: '9400.00',
        },
        last_billing_run: db.runs[0] ?? null,
      }
      return HttpResponse.json(dashboard, { headers: corsHeaders(request) })
    }),

    // ------------------------------------------------------------ preflight
    http.options('*/dashboard', ({ request }) => preflight(request)),
  ]
}
