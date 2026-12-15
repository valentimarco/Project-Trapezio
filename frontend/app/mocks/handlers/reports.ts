import { HttpResponse, http } from 'msw'
import type { HttpHandler } from 'msw'
import type { MockDeps } from '../db'
import type { ChaseItem, SubscriptionDue } from '~/types'
import { corsHeaders, errorJson, intParam, preflight } from './passthrough'

/**
 * The reports fakes (`GET /reports/subscriptions-due` and
 * `GET /reports/chase-list`): read-only derivations, never mutations.
 * Nothing here invents an amount or a status — the rows join what the real
 * API serves (active subscriptions, placements, account managers) with the
 * mock db's invoices and charges. Both lists are paged here after the
 * derivation, since the real API has no such report endpoints.
 */

/** The real API's list page cap and the safety cap for the fetch-all loops. */
const REAL_PAGE = 200
const MAX_PAGES = 10

/** The fields of a real subscription the due report shows. */
interface RealSubscription {
  id: string
  client_id: string
  amount: string
  renewal_day: number
  status: string
}

/** `YYYY-MM-01` of the current month, from a plain local `Date`. */
function firstOfMonth(): string {
  const now = new Date()
  return `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, '0')}-01`
}

/** Case-insensitive text order, matching the table's comparator. */
function compareText(a: string, b: string): number {
  const left = a.toLowerCase()
  const right = b.toLowerCase()
  return left < right ? -1 : left > right ? 1 : 0
}

/**
 * Every active real subscription, paged through the real API; null when it
 * could not be read at all or answered with an error.
 */
async function loadActiveSubscriptions(deps: MockDeps, request: Request): Promise<RealSubscription[] | null> {
  const subscriptions: RealSubscription[] = []
  let offset = 0
  for (let page = 0; page < MAX_PAGES; page++) {
    const url = new URL('/subscriptions', request.url)
    url.searchParams.set('status', 'active')
    url.searchParams.set('limit', String(REAL_PAGE))
    url.searchParams.set('offset', String(offset))
    let res: Response
    try {
      res = await deps.realFetch(new Request(url.toString()))
    } catch {
      return null
    }
    if (!res.ok) return null
    const body = await res.json() as { items?: RealSubscription[]; total?: number }
    const items = Array.isArray(body.items) ? body.items : []
    subscriptions.push(...items)
    offset += items.length
    if (items.length === 0 || offset >= (body.total ?? subscriptions.length)) break
  }
  return subscriptions
}

export function createReportHandlers(deps: MockDeps): HttpHandler[] {
  return [
    // ------------------------------------------------- subscriptions due
    http.get('*/reports/subscriptions-due', async ({ request }) => {
      const db = deps.db()
      const url = new URL(request.url)
      const subscriptions = await loadActiveSubscriptions(deps, request)
      if (subscriptions === null) {
        return errorJson(request, 503, 'unhealthy', 'Cannot load the active subscriptions')
      }

      // A subscription billed by any invoice charge of any scenario is not due.
      const billedSubscriptionIds = new Set<string>()
      for (const scenario of Object.values(db.scenarios)) {
        for (const charge of scenario.current.charges ?? []) {
          if (charge.subscription_id) billedSubscriptionIds.add(charge.subscription_id)
        }
      }

      const periodStart = url.searchParams.get('period_start') || firstOfMonth()
      const clientNames = new Map<string, string>()

      async function clientName(clientId: string): Promise<string> {
        const fixtureName = db.clients[clientId]?.name
        if (fixtureName) return fixtureName
        const cached = clientNames.get(clientId)
        if (cached !== undefined) return cached
        let name = 'Unknown'
        try {
          const res = await deps.realFetch(new Request(new URL('/clients/' + clientId, url.origin).toString()))
          if (res.ok) {
            const body = await res.json() as { name?: unknown }
            if (typeof body.name === 'string' && body.name !== '') name = body.name
          }
        } catch {
          // Unknown: the row still renders.
        }
        clientNames.set(clientId, name)
        return name
      }

      const due = subscriptions.filter(subscription => !billedSubscriptionIds.has(subscription.id))
      const items: SubscriptionDue[] = []
      for (const subscription of due) {
        items.push({
          subscription_id: subscription.id,
          client_id: subscription.client_id,
          client_name: await clientName(subscription.client_id),
          amount: subscription.amount,
          renewal_day: subscription.renewal_day,
          period_start: periodStart,
        })
      }
      items.sort((a, b) => compareText(a.client_name, b.client_name))

      const limit = intParam(url, 'limit', 50)
      const offset = intParam(url, 'offset', 0)
      return HttpResponse.json(
        { items: items.slice(offset, offset + limit), total: items.length },
        { headers: corsHeaders(request) },
      )
    }),

    // ----------------------------------------------------------- chase list
    http.get('*/reports/chase-list', async ({ request }) => {
      const db = deps.db()
      const url = new URL(request.url)

      const placementManagers = new Map<string, string | null | undefined>()
      const managerNames = new Map<string, string>()

      /** The account manager of a real placement; null when it has none, undefined when unresolved. */
      async function accountManagerOf(placementId: string): Promise<string | null | undefined> {
        if (placementManagers.has(placementId)) return placementManagers.get(placementId)
        let managerId: string | null | undefined
        try {
          const res = await deps.realFetch(new Request(new URL('/placements/' + placementId, url.origin).toString()))
          if (res.ok) {
            const body = await res.json() as { account_manager_id?: unknown }
            managerId = typeof body.account_manager_id === 'string' && body.account_manager_id !== ''
              ? body.account_manager_id
              : null
          }
        } catch {
          // Unresolved: the invoice is listed under "No account manager".
        }
        placementManagers.set(placementId, managerId)
        return managerId
      }

      async function accountManagerName(managerId: string): Promise<string> {
        const cached = managerNames.get(managerId)
        if (cached !== undefined) return cached
        let name = 'Unknown'
        try {
          const res = await deps.realFetch(new Request(new URL('/account-managers/' + managerId, url.origin).toString()))
          if (res.ok) {
            const body = await res.json() as { name?: unknown }
            if (typeof body.name === 'string' && body.name !== '') name = body.name
          }
        } catch {
          // Name unknown: the row still renders with the id-based fallback.
        }
        managerNames.set(managerId, name)
        return name
      }

      const rows: ChaseItem[] = []
      for (const scenario of Object.values(db.scenarios)) {
        const current = scenario.current
        if (current.status !== 'blocked') continue
        const managerIds = new Set<string | null>()
        for (const charge of current.charges ?? []) {
          if (!charge.placement_id) continue
          const managerId = await accountManagerOf(charge.placement_id)
          managerIds.add(managerId ?? null)
        }
        // No placement charges (or none resolved): the invoice has no account manager.
        if (managerIds.size === 0) managerIds.add(null)

        const missing = (current.missing ?? []).map(item => item.label)
        for (const managerId of managerIds) {
          rows.push({
            account_manager_id: managerId,
            account_manager_name: managerId === null ? 'No account manager' : await accountManagerName(managerId),
            invoice_id: current.id,
            client_id: current.client_id,
            client_name: current.client_name,
            missing,
          })
        }
      }
      rows.sort((a, b) => compareText(a.account_manager_name, b.account_manager_name)
        || compareText(a.client_name, b.client_name))

      const limit = intParam(url, 'limit', 50)
      const offset = intParam(url, 'offset', 0)
      return HttpResponse.json(
        { items: rows.slice(offset, offset + limit), total: rows.length },
        { headers: corsHeaders(request) },
      )
    }),

    // ------------------------------------------------------------ preflight
    http.options('*/reports/subscriptions-due', ({ request }) => preflight(request)),
    http.options('*/reports/chase-list', ({ request }) => preflight(request)),
  ]
}
