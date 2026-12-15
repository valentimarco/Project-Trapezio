import { HttpResponse, http } from 'msw'
import type { HttpHandler } from 'msw'
import { saveDb } from '../db'
import type { MockDb } from '../db'
import { fixtureClients } from '../fixtures/clients'
import { moneyToCents } from '../manualInvoice'
import type { Client, Notification, Placement, PlacementWithNames } from '~/types'

/** Everything the pass-through handlers need from the outside world. */
export interface PassthroughDeps {
  /**
   * Performs a request against the real API. The browser default is
   * `req => fetch(bypass(req))`; tests substitute a map-serving fake,
   * so the handlers run in Node without any server.
   */
  realFetch: (req: Request) => Promise<Response>
  /** The live mock db. */
  db: () => MockDb
}

/** openapi.yaml's `Client`: what the real API serves, before the billing decoration. */
type UndecoratedClient = Omit<Client, 'rules_configured' | 'template_id' | 'created_by_import_id'>

/** The request body of `PUT /clients/{id}` (name and fee are required, billing_config optional). */
type ClientInput = { name?: unknown; fee_percentage?: string | number; billing_config?: Client['billing_config'] }

/** The fixture ids: db entries for these are served instead of the real API; everything else passes through. */
const FIXTURE_IDS = new Set(fixtureClients.map(c => c.id))
/** The real API's list page cap. */
const REAL_PAGE = 200
/** Safety cap for the fetch-all-real loops (25 × 200 = 5000 records). */
const MAX_PAGES = 25

/**
 * The API is cross-origin (`:3000` app → `:8080` API), and a response the
 * worker synthesizes does not inherit the real backend's CORS headers —
 * without these the app could not read a single mocked response. The
 * origin is echoed back (the real API allows the app origin the same
 * way). Exported for Task 7's billing handlers, which need them too.
 */
export function corsHeaders(request: Request): Record<string, string> {
  const origin = request.headers.get('origin')
  return { 'Access-Control-Allow-Origin': origin ?? '*', Vary: 'Origin' }
}

/** A preflight answer for a mock-owned path (relayed real responses already carry the real API's own CORS). */
export function preflight(request: Request): Response {
  return new HttpResponse(null, {
    status: 204,
    headers: {
      ...corsHeaders(request),
      'Access-Control-Allow-Methods': 'GET, POST, PUT, DELETE, OPTIONS',
      // Whatever the browser asked for (content-type, tracing headers, …).
      'Access-Control-Allow-Headers': request.headers.get('access-control-request-headers') ?? 'content-type',
      'Access-Control-Max-Age': '86400',
    },
  })
}

function nowIso(): string {
  return new Date().toISOString()
}

/** Parses a non-negative integer query parameter (`limit`, `offset`). Exported for the billing handlers. */
export function intParam(url: URL, name: string, fallback: number): number {
  const raw = url.searchParams.get(name)
  if (raw === null) return fallback
  const v = Number(raw)
  return Number.isInteger(v) && v >= 0 ? v : fallback
}

/** Performs a real request; null when it could not be performed at all (backend down). */
async function realRes(deps: PassthroughDeps, req: Request): Promise<Response | null> {
  try {
    return await deps.realFetch(req)
  } catch {
    return null
  }
}

/** The error envelope of the API contract, with the CORS the mock must add itself. Exported for the billing handlers. */
export function errorJson(request: Request, status: number, code: string, message: string, details?: unknown): Response {
  return HttpResponse.json(
    { error: { code, message, ...(details !== undefined ? { details } : {}) } },
    { status, headers: corsHeaders(request) },
  )
}

/**
 * Adds the billing contract's three fields, each from its single source
 * of truth: `db.rules[id]` owns `rules_configured` and `template_id` (a
 * rules save is the only thing that flips them, so a copied response
 * body — which the worker may already have decorated — must never freeze
 * them), with the fixture entries as the default for fixture ids; the
 * overlay (`db.clients[id]`, lazily written by the bridge) owns only
 * `created_by_import_id`.
 */
function decorate(c: UndecoratedClient, db: MockDb): Client {
  const rules = db.rules[c.id]
  const fixtureDefaults = FIXTURE_IDS.has(c.id) ? db.clients[c.id] : undefined
  return {
    ...c,
    rules_configured: rules?.configured ?? fixtureDefaults?.rules_configured ?? false,
    // An explicit `template_id: null` from a rules save means "the
    // default template" — it must not resurrect the seed's value.
    template_id: rules !== undefined ? rules.template_id : fixtureDefaults?.template_id ?? null,
    created_by_import_id: db.clients[c.id]?.created_by_import_id ?? null,
  }
}

/**
 * Hands a real response back to the app. The raw `fetch(bypass(...))`
 * response is CORS-filtered — its headers never expose
 * `Access-Control-Allow-Origin` to the page — and a response the worker
 * re-serves goes through the Fetch spec's CORS check, so returning it
 * as-is would surface as `TypeError: Failed to fetch` in the app. This
 * rebuilds it with the readable headers it has plus the CORS the mock
 * must add itself (status, statusText and body are preserved; a 204
 * must be built without a body).
 */
function relay(res: Response, request: Request): Response {
  const headers = new Headers()
  for (const [name, value] of res.headers) headers.set(name, value)
  for (const [name, value] of Object.entries(corsHeaders(request))) headers.set(name, value)
  return new Response(res.status === 204 ? null : res.body, { status: res.status, statusText: res.statusText, headers })
}

/** The fixture clients as the list shows them, filtered the way the real API filters. */
function fixtureView(db: MockDb, q: string | null, onlyRulesMissing: boolean): Client[] {
  let items = Object.values(db.clients).filter(c => FIXTURE_IDS.has(c.id)).map(c => decorate(c, db))
  if (onlyRulesMissing) items = items.filter(c => !c.rules_configured)
  if (q) items = items.filter(c => c.name.toLowerCase().includes(q.toLowerCase()))
  return items
}

/**
 * Every real client, paged through 200 at a time — the decoration
 * decides `rules_missing`, so the whole list must be seen before the
 * filter can run. A `Response` return relays a real error; an empty
 * array means the real API could not be reached at all.
 */
async function fetchAllRealClients(deps: PassthroughDeps, origin: string, q: string | null): Promise<UndecoratedClient[] | Response> {
  const out: UndecoratedClient[] = []
  let offset = 0
  for (let page = 0; page < MAX_PAGES; page++) {
    const u = new URL('/clients', origin)
    u.searchParams.set('limit', String(REAL_PAGE))
    u.searchParams.set('offset', String(offset))
    if (q) u.searchParams.set('q', q)
    const res = await realRes(deps, new Request(u.toString()))
    if (!res) break
    if (!res.ok) return res
    const body = await res.json() as { items?: UndecoratedClient[]; total?: number }
    const items = body.items ?? []
    out.push(...items)
    offset += items.length
    if (items.length === 0 || offset >= (body.total ?? out.length)) break
  }
  return out
}

/**
 * Every real client, decorated — exactly the view the `rules_missing`
 * filter counts over (the real API has no such filter: it only reads
 * `q`, so the count must be made client-side from every page). Exported
 * for the dashboard, whose `clients_rules_missing` must equal that
 * filter's total. Null when the real API answered with an error; an
 * empty array when it could not be reached at all (the soft-fail the
 * pass-through legs use too).
 */
export async function fetchDecoratedRealClients(deps: PassthroughDeps, origin: string): Promise<Client[] | null> {
  const real = await fetchAllRealClients(deps, origin, null)
  if (real instanceof Response) return null
  return real.map(c => decorate(c, deps.db()))
}

/** Every real notification, paged through the same way, so the merge and its paging are exact. */
async function fetchAllRealNotifications(deps: PassthroughDeps, origin: string, unreadOnly: boolean): Promise<Notification[] | Response> {
  const out: Notification[] = []
  let offset = 0
  for (let page = 0; page < MAX_PAGES; page++) {
    const u = new URL('/notifications', origin)
    u.searchParams.set('limit', String(REAL_PAGE))
    u.searchParams.set('offset', String(offset))
    if (unreadOnly) u.searchParams.set('unread', 'true')
    const res = await realRes(deps, new Request(u.toString()))
    if (!res) break
    if (!res.ok) return res
    const body = await res.json() as { items?: Notification[]; total?: number }
    const items = body.items ?? []
    out.push(...items)
    offset += items.length
    if (items.length === 0 || offset >= (body.total ?? out.length)) break
  }
  return out
}

/**
 * The pass-through surface of the billing contract (the design's
 * boundary: real entities keep coming from the real API; the mock adds
 * the billing fields, the fixture clients and the mock notifications).
 *
 * Failure policy, kept deliberate: when the real API answers, its
 * status (200 or error) is relayed as-is; when it cannot be reached
 * at all, the client and notification handlers still serve their mock
 * data (the billing screens must work before the backend exists),
 * while placements — a purely real resource — fail like the backend
 * fails. Placement creation adds the billing contract's required role:
 * the real backend does not know roles yet, so the mock validates the
 * body, checks duplicate roles per client and candidate, forwards the
 * rest to the real `POST /placements`, and stores the role in the
 * `db.placementRoles` overlay.
 *
 * The `OPTIONS` preflights are answered here for these paths only:
 * relaying them would send them to the real API (whose CORS allows
 * the app origin), but with the backend down every mutation would
 * die on a failed preflight before the mock could answer it.
 */
export function createPassthroughHandlers(deps: PassthroughDeps): HttpHandler[] {
  /** Placement join names, cached per `{kind}/{id}` (also caches "Unknown" negatives). */
  const names = new Map<string, string>()
  /** Candidate roles cached alongside the candidate join, null when the candidate has none. */
  const candidateRoles = new Map<string, string | null>()

  async function joinName(
    kind: 'clients' | 'candidates' | 'account-managers',
    id: string | null | undefined,
    pick: (body: Record<string, unknown>) => string,
    origin: string,
    onBody?: (body: Record<string, unknown>) => void,
  ): Promise<string> {
    if (!id) return 'Unknown'
    const key = `${kind}/${id}`
    const cached = names.get(key)
    if (cached !== undefined) return cached
    let name = 'Unknown'
    try {
      const res = await deps.realFetch(new Request(new URL(`/${kind}/${id}`, origin).toString()))
      if (res.ok) {
        const body = await res.json() as Record<string, unknown>
        const picked = pick(body)
        if (picked) name = picked
        onBody?.(body)
      }
    } catch {
      // Name unknown: the placement row still renders.
    }
    names.set(key, name)
    return name
  }

  /** A candidate's joined name and own role, sharing the candidate join cache. */
  async function joinCandidate(
    id: string | null | undefined,
    origin: string,
  ): Promise<{ name: string; role: string | null }> {
    const name = await joinName(
      'candidates',
      id,
      b => [b.first_name, b.last_name].filter(v => typeof v === 'string' && v).join(' '),
      origin,
      (b) => {
        if (id) candidateRoles.set(id, typeof b.main_role === 'string' ? b.main_role : null)
      },
    )
    return { name, role: id ? candidateRoles.get(id) ?? null : null }
  }

  /** The rows the billing contract serves: each real placement plus the names it references and its role. */
  async function decoratePlacements(rows: Placement[], origin: string): Promise<PlacementWithNames[]> {
    const db = deps.db()
    return Promise.all(rows.map(async (p) => {
      const [clientName, candidate, accountManagerName] = await Promise.all([
        joinName('clients', p.client_id, b => (typeof b.name === 'string' ? b.name : ''), origin),
        joinCandidate(p.candidate_id, origin),
        joinName('account-managers', p.account_manager_id, b => (typeof b.name === 'string' ? b.name : ''), origin),
      ])
      const role = db.placementRoles?.[p.id] ?? p.role ?? candidate.role ?? null
      return {
        ...p,
        client_name: clientName,
        candidate_name: candidate.name,
        account_manager_name: accountManagerName,
        role,
      }
    }))
  }

  return [
    // -------------------------------------------------------------- clients
    http.get('*/clients', async ({ request }) => {
      const db = deps.db()
      const url = new URL(request.url)
      const q = url.searchParams.get('q')
      const limit = intParam(url, 'limit', 50)
      const offset = intParam(url, 'offset', 0)
      const cors = corsHeaders(request)

      // The fixture clients come first, then the real page that follows them.
      const fixtures = fixtureView(db, q, false)

      // rules_missing is decided by the decoration, so every real page must be seen first.
      if (url.searchParams.get('rules_missing') === 'true') {
        const real = await fetchAllRealClients(deps, url.origin, q)
        if (real instanceof Response) return relay(real, request)
        const merged = [
          ...fixtureView(db, q, true),
          ...real.map(c => decorate(c, db)).filter(c => !c.rules_configured),
        ]
        return HttpResponse.json({ items: merged.slice(offset, offset + limit), total: merged.length }, { headers: cors })
      }

      // One real page, its offset shifted by the fixtures in front of it, so paging stays seamless.
      const realUrl = new URL(request.url)
      realUrl.searchParams.delete('rules_missing')
      realUrl.searchParams.set('offset', String(Math.max(0, offset - fixtures.length)))
      const res = await realRes(deps, new Request(realUrl.toString()))
      if (res && !res.ok) return relay(res, request)
      const body = (res ? await res.json() : { items: [] }) as { items?: UndecoratedClient[]; total?: number }
      const realItems = (body.items ?? []).map(c => decorate(c, db))
      const head = fixtures.slice(offset, offset + limit)
      const room = Math.max(0, limit - head.length)
      return HttpResponse.json(
        {
          items: [...head, ...realItems.slice(0, room)],
          total: (body.total ?? realItems.length) + fixtures.length,
        },
        { headers: cors },
      )
    }),

    http.get('*/clients/:id', async ({ request, params }) => {
      const db = deps.db()
      const id = String(params.id ?? '')

      // A fixture id: served from the db, decorated so a rules save
      // (db.rules) is reflected here too.
      if (FIXTURE_IDS.has(id)) {
        const entry = db.clients[id]
        if (!entry) return errorJson(request, 404, 'not_found', 'Client not found')
        return HttpResponse.json(decorate(entry, db), { headers: corsHeaders(request) })
      }

      const res = await realRes(deps, request)
      // An unreachable real API fails the request the way the backend itself would.
      if (!res) return HttpResponse.error()
      if (!res.ok) return relay(res, request)
      return HttpResponse.json(decorate(await res.json() as UndecoratedClient, db), { headers: corsHeaders(request) })
    }),

    http.put('*/clients/:id', async ({ request, params }) => {
      const db = deps.db()
      const id = String(params.id ?? '')

      // A fixture id: an edit of the mock's own record.
      if (FIXTURE_IDS.has(id)) {
        const entry = db.clients[id]
        if (!entry) return errorJson(request, 404, 'not_found', 'Client not found')
        const input = await request.json() as ClientInput
        if (typeof input?.name !== 'string' || input.name === '') {
          return errorJson(request, 422, 'validation_failed', 'Invalid client', [{ field: 'name', rule: 'required', message: 'Name is required' }])
        }
        entry.name = input.name
        // The app sends money/percent as strings by contract; a number is only formatted, never parsed back.
        entry.fee_percentage = typeof input.fee_percentage === 'string' ? input.fee_percentage : Number(input.fee_percentage).toFixed(2)
        if (input.billing_config !== undefined) entry.billing_config = input.billing_config
        entry.updated_at = nowIso()
        saveDb(db)
        return HttpResponse.json(decorate(entry, db), { headers: corsHeaders(request) })
      }

      // A real id: the editable fields belong to the real API (body forwarded untouched).
      const res = await realRes(deps, request)
      if (!res) return HttpResponse.error()
      if (!res.ok) return relay(res, request)
      const body = await res.json() as UndecoratedClient
      names.delete(`clients/${id}`) // a rename invalidates the placements join
      return HttpResponse.json(decorate(body, db), { headers: corsHeaders(request) })
    }),

    http.delete('*/clients/:id', async ({ request, params }) => {
      const db = deps.db()
      const id = String(params.id ?? '')

      // A fixture id: the scripted invoices reference it, so it stays.
      if (FIXTURE_IDS.has(id)) {
        const count = Object.values(db.scenarios).filter(s => s.current.client_id === id).length
        return errorJson(request, 409, 'in_use', `This client is referenced by ${count === 1 ? '1 invoice' : `${count} invoices`}`, [{ resource: 'invoices', count }])
      }

      const res = await realRes(deps, request)
      if (!res) return HttpResponse.error()
      if (res.ok) {
        // The overlay entry (if any) is stale now.
        if (db.clients[id] !== undefined) {
          delete db.clients[id]
          saveDb(db)
        }
        names.delete(`clients/${id}`)
      }
      return relay(res, request)
    }),

    // ----------------------------------------------------------- placements
    // Names and roles joined from real GETs, cached per id — the only thing
    // the billing contract adds here (PlacementWithNames).
    http.get('*/placements', async ({ request }) => {
      const url = new URL(request.url)
      const cors = corsHeaders(request)

      // `unbilled`: the success fees that are due but on no invoice yet.
      // The real API cannot answer it, so every page is read for the other
      // filters and the filtered list is paged here.
      if (url.searchParams.get('unbilled') === 'true') {
        const all: Placement[] = []
        let offset = 0
        for (let page = 0; page < MAX_PAGES; page++) {
          const next = new URL(request.url)
          next.searchParams.delete('unbilled')
          next.searchParams.set('limit', String(REAL_PAGE))
          next.searchParams.set('offset', String(offset))
          const res = await realRes(deps, new Request(next.toString()))
          if (!res) return HttpResponse.error()
          if (!res.ok) return relay(res, request)
          const body = await res.json() as { items?: Placement[]; total?: number }
          const items = body.items ?? []
          all.push(...items)
          offset += items.length
          if (items.length === 0 || offset >= (body.total ?? all.length)) break
        }
        const today = new Date().toISOString().slice(0, 10)
        const billed = new Set<string>()
        for (const scenario of Object.values(deps.db().scenarios)) {
          for (const charge of scenario.current.charges ?? []) {
            if (charge.placement_id) billed.add(charge.placement_id)
          }
        }
        const unbilled = all.filter(placement =>
          typeof placement.start_date === 'string'
          && placement.start_date !== ''
          && placement.start_date <= today
          && !billed.has(placement.id),
        )
        const limit = intParam(url, 'limit', 50)
        const start = intParam(url, 'offset', 0)
        const rows = unbilled.slice(start, start + limit)
        return HttpResponse.json(
          { items: await decoratePlacements(rows, url.origin), total: unbilled.length },
          { headers: cors },
        )
      }

      const res = await realRes(deps, request)
      if (!res) return HttpResponse.error()
      if (!res.ok) return relay(res, request)
      const body = await res.json() as { items?: Placement[]; total?: number }
      const items = await decoratePlacements(body.items ?? [], url.origin)
      return HttpResponse.json({ items, total: body.total ?? items.length }, { headers: cors })
    }),

    // Create by hand. The real backend does not know roles yet, so the role
    // lives in the mock overlay (`db.placementRoles`) while every other field
    // is forwarded to the real POST /placements. Validation, the
    // per-client duplicate-role check and the join-name decoration are the
    // mock's.
    http.post('*/placements', async ({ request }) => {
      const db = deps.db()
      const origin = new URL(request.url).origin
      const input = await request.json() as Record<string, unknown> | null
      const errors: { field: string; rule: string; message: string }[] = []

      const requiredIds = [
        ['client_id', 'A client is required'],
        ['candidate_id', 'A candidate is required'],
        ['account_manager_id', 'An account manager is required'],
      ] as const
      for (const [field, message] of requiredIds) {
        const value = input?.[field]
        if (typeof value !== 'string' || value.trim() === '') {
          errors.push({ field, rule: 'required', message })
        }
      }

      const roleValue = input?.role
      let role = ''
      if (typeof roleValue !== 'string' || roleValue.trim() === '') {
        errors.push({ field: 'role', rule: 'required', message: 'A role is required' })
      } else if (roleValue.length > 200) {
        errors.push({ field: 'role', rule: 'max_length', message: 'Role must be at most 200 characters' })
      } else {
        role = roleValue
      }

      const datePattern = /^\d{4}-\d{2}-\d{2}$/
      const signedAt = input?.signed_at
      if (typeof signedAt !== 'string' || !datePattern.test(signedAt)) {
        errors.push({ field: 'signed_at', rule: 'format', message: 'signed_at must be a YYYY-MM-DD date' })
      }
      const startDate = input?.start_date
      if (startDate !== undefined && startDate !== null
        && (typeof startDate !== 'string' || !datePattern.test(startDate))) {
        errors.push({ field: 'start_date', rule: 'format', message: 'start_date must be a YYYY-MM-DD date' })
      }
      const endDate = input?.end_date
      if (endDate !== undefined && endDate !== null
        && (typeof endDate !== 'string' || !datePattern.test(endDate))) {
        errors.push({ field: 'end_date', rule: 'format', message: 'end_date must be a YYYY-MM-DD date' })
      }
      if (typeof startDate === 'string' && typeof endDate === 'string'
        && datePattern.test(startDate) && datePattern.test(endDate) && endDate < startDate) {
        errors.push({ field: 'end_date', rule: 'range', message: 'end_date cannot be before start_date' })
      }

      const ralValue = input?.ral
      if (ralValue === undefined || ralValue === null
        || (typeof ralValue !== 'string' && typeof ralValue !== 'number')) {
        errors.push({ field: 'ral', rule: 'required', message: 'A RAL is required' })
      } else {
        const cents = moneyToCents(String(ralValue).trim())
        if (cents === null) {
          errors.push({ field: 'ral', rule: 'format', message: 'ral must be a number' })
        } else if (cents <= 0) {
          errors.push({ field: 'ral', rule: 'min', message: 'ral must be greater than 0' })
        }
      }

      if (errors.length > 0) {
        return errorJson(request, 422, 'validation_failed', 'Invalid placement', errors)
      }

      const clientId = input!.client_id as string
      const candidateId = input!.candidate_id as string

      // The six fixture clients live only in this mock: the real backend has no
      // record of them, so a placement for one can never be stored. Say so,
      // instead of letting the backend answer "referenced record does not exist".
      if (FIXTURE_IDS.has(clientId)) {
        return errorJson(request, 422, 'invalid_reference', 'Demo client', [{
          field: 'client_id',
          rule: 'exists',
          message: 'This is a demo client with no real record: pick one of your imported clients',
        }])
      }

      const listUrl = new URL('/placements', request.url)
      listUrl.searchParams.set('client_id', clientId)
      listUrl.searchParams.set('candidate_id', candidateId)
      listUrl.searchParams.set('limit', '200')
      const listRes = await realRes(deps, new Request(listUrl.toString()))
      if (!listRes) return HttpResponse.error()
      if (!listRes.ok) return relay(listRes, request)
      const listBody = await listRes.json() as { items?: Placement[]; total?: number }
      const wantedRole = role.trim().toLowerCase()
      for (const row of listBody.items ?? []) {
        const effective: string | null = db.placementRoles?.[row.id]
          ?? row.role
          ?? (await joinCandidate(row.candidate_id, origin)).role
          ?? null
        if (effective !== null && effective.trim().toLowerCase() === wantedRole) {
          return errorJson(request, 409, 'duplicate', 'This candidate already has this role at this client')
        }
      }

      // The backend now stores the role itself: forward the body untouched.
      const forwarded = input ?? {}
      const createRes = await realRes(deps, new Request(new URL('/placements', request.url), {
        method: 'POST',
        headers: { 'content-type': 'application/json' },
        body: JSON.stringify(forwarded),
      }))
      if (!createRes) return HttpResponse.error()
      if (!createRes.ok) return relay(createRes, request)
      const created = await createRes.json() as Placement
      const [decorated] = await decoratePlacements([created], origin)
      return HttpResponse.json(decorated, { status: 201, headers: corsHeaders(request) })
    }),

    // -------------------------------------------------------- notifications
    // Real ones plus the mock's own, newest first, paged exactly.
    http.get('*/notifications', async ({ request }) => {
      const db = deps.db()
      const url = new URL(request.url)
      const unreadOnly = url.searchParams.get('unread') === 'true'
      const limit = intParam(url, 'limit', 50)
      const offset = intParam(url, 'offset', 0)

      const real = await fetchAllRealNotifications(deps, url.origin, unreadOnly)
      if (real instanceof Response) return relay(real, request)
      const mock = db.notifications.filter(n => !unreadOnly || !n.read_at)
      const merged = [...real, ...mock].sort((a, b) => (a.created_at < b.created_at ? 1 : a.created_at > b.created_at ? -1 : 0))
      return HttpResponse.json({ items: merged.slice(offset, offset + limit), total: merged.length }, { headers: corsHeaders(request) })
    }),

    // Mark-all: a billing-contract endpoint; the real API only knows
    // per-id reads, so the mock marks its own and forwards one per real
    // unread notification.
    http.post('*/notifications/read-all', async ({ request }) => {
      const db = deps.db()
      const origin = new URL(request.url).origin
      try {
        const u = new URL('/notifications', origin)
        u.searchParams.set('unread', 'true')
        u.searchParams.set('limit', String(REAL_PAGE))
        const res = await deps.realFetch(new Request(u.toString()))
        if (res.ok) {
          const body = await res.json() as { items?: Notification[] }
          for (const n of body.items ?? []) {
            if (!n.read_at) await deps.realFetch(new Request(new URL(`/notifications/${n.id}/read`, origin).toString(), { method: 'POST' }))
          }
        }
      } catch {
        // Real API unreachable: the mock ones below are all there is.
      }
      let changed = false
      for (const n of db.notifications) {
        if (!n.read_at) {
          n.read_at = nowIso()
          changed = true
        }
      }
      if (changed) saveDb(db)
      return new HttpResponse(null, { status: 204, headers: corsHeaders(request) })
    }),

    // Mark-one: the mock's own notification ids never exist on the real
    // API, so they are answered here; everything else passes through.
    http.post('*/notifications/:id/read', async ({ request, params }) => {
      const db = deps.db()
      const id = String(params.id ?? '')
      const mock = db.notifications.find(n => n.id === id)
      if (mock) {
        if (!mock.read_at) {
          mock.read_at = nowIso()
          saveDb(db)
        }
        return new HttpResponse(null, { status: 204, headers: corsHeaders(request) })
      }
      const res = await realRes(deps, request)
      if (!res) return HttpResponse.error()
      return relay(res, request)
    }),

    // -------------------------------------------------------------- preflight
    // CORS answers for the mock-owned paths only — a global OPTIONS
    // handler would also eat the preflights of the real endpoints
    // (tus uploads), whose real CORS headers expose what those need.
    http.options('*/clients', ({ request }) => preflight(request)),
    http.options('*/clients/:id', ({ request }) => preflight(request)),
    http.options('*/placements', ({ request }) => preflight(request)),
    http.options('*/notifications', ({ request }) => preflight(request)),
    http.options('*/notifications/read-all', ({ request }) => preflight(request)),
    http.options('*/notifications/:id/read', ({ request }) => preflight(request)),
  ]
}
