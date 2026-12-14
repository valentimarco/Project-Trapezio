import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import type { HttpHandler } from 'msw'
import { mswFetch } from './helpers/mswFetch'
import { resetDb, testDb } from '../../app/mocks/db'
import { fixtureClients } from '../../app/mocks/fixtures/clients'
import { CH_B, INV_A, INV_B, INV_D, INV_G, INV_O, INV_R1, INV_R2, P_B } from '../../app/mocks/fixtures/invoices'
import { RUN_2 } from '../../app/mocks/fixtures/runs'
import { createBillingRunsHandlers } from '../../app/mocks/handlers/billingRuns'
import { createDashboardHandlers } from '../../app/mocks/handlers/dashboard'
import { createInvoiceHandlers } from '../../app/mocks/handlers/invoices'
import { createPassthroughHandlers } from '../../app/mocks/handlers/passthrough'
import { createRulesHandlers } from '../../app/mocks/handlers/rules'
import { createSettingsHandlers } from '../../app/mocks/handlers/settings'
import { createTemplatesHandlers } from '../../app/mocks/handlers/templates'
import { useEventsStore } from '../../app/stores/events'
import type { GyverEvent } from '../../app/utils/eventRouting'
import type { RuleSet } from '../../app/types'

const API = 'http://localhost:8080'

/** The brief's client / invoice constants, from the fixture ids. */
const ACME = fixtureClients[0]!.id
const BETA_C = fixtureClients[1]!.id
const GAMMA_C = fixtureClients[3]!.id
const ACME_INV = INV_A
const BETA = INV_B
const GAMMA = INV_G
const DELTA = INV_D
const OMEGA = INV_O
const BETA_P = P_B
const BETA_CH = CH_B

/** Every call the mock made against the "real API". */
const calls: { method: string; path: string }[] = []

/** The "real API" stand-in: serves the test's `real({...})` path → JSON map (404 for unknown paths). */
let realMap: Record<string, unknown> = {}

function real(map: Record<string, unknown>) {
  realMap = map
}

function json(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } })
}

const fakeReal = async (req: Request): Promise<Response> => {
  const url = new URL(req.url)
  calls.push({ method: req.method, path: url.pathname })
  const value = realMap[url.pathname]
  if (typeof value === 'function') {
    const served = (value as (u: URL) => unknown)(url)
    return served instanceof Response ? served : json(served)
  }
  if (value === undefined) return json({ error: { code: 'not_found', message: `no real handler for ${req.method} ${url.pathname}` } }, 404)
  return json(value)
}

const t = '2026-12-13T10:00:00Z'

/** A real API client row (what openapi.yaml serves, before the billing decoration). */
function realClientRow(id: string): Record<string, unknown> {
  return { id, name: `Real Co ${id}`, fee_percentage: '15.00', billing_config: {}, created_at: t, updated_at: t }
}

/** Every billing handler factory, wired exactly like browser.ts (passthrough last: the dashboard test compares its `rules_missing` total). */
const handlers: HttpHandler[] = [
  ...createDashboardHandlers({ realFetch: fakeReal, db: testDb }),
  ...createSettingsHandlers({ realFetch: fakeReal, db: testDb }),
  ...createRulesHandlers({ realFetch: fakeReal, db: testDb }),
  ...createTemplatesHandlers({ realFetch: fakeReal, db: testDb }),
  ...createBillingRunsHandlers({ realFetch: fakeReal, db: testDb }),
  ...createInvoiceHandlers({ realFetch: fakeReal, db: testDb }),
  ...createPassthroughHandlers({ realFetch: fakeReal, db: testDb }),
]

/** Dispatches through msw's `handler.run()` (see helpers/mswFetch.ts for why not setupServer). */
async function fetch(input: string, init?: RequestInit): Promise<Response> {
  return mswFetch(handlers, input, init)
}

/** POST/PUT returning the parsed body; the raw variants return the Response. */
const CT = { 'content-type': 'application/json' }
async function post(path: string, body?: unknown): Promise<any> {
  return (await fetch(`${API}${path}`, { method: 'POST', headers: CT, body: JSON.stringify(body ?? {}) })).json()
}
async function postRaw(path: string, body?: unknown): Promise<Response> {
  return fetch(`${API}${path}`, { method: 'POST', headers: CT, body: JSON.stringify(body ?? {}) })
}
async function get(path: string): Promise<any> {
  return (await fetch(`${API}${path}`)).json()
}
async function put(path: string, body?: unknown): Promise<any> {
  return (await fetch(`${API}${path}`, { method: 'PUT', headers: CT, body: JSON.stringify(body ?? {}) })).json()
}
async function putRaw(path: string, body?: unknown): Promise<Response> {
  return fetch(`${API}${path}`, { method: 'PUT', headers: CT, body: JSON.stringify(body ?? {}) })
}

/** Everything `mockEmit` pushed into the events store, notifications and `changed` alike. */
let events: GyverEvent[] = []
function emitted(): GyverEvent[] {
  return events
}

describe('billing contract fakes', () => {
  beforeEach(() => {
    localStorage.clear()
    resetDb()
    realMap = {}
    calls.length = 0
    vi.useFakeTimers()
    setActivePinia(createPinia())
    events = []
    useEventsStore().onEvent(e => events.push(e))
  })
  afterEach(() => {
    vi.useRealTimers()
  })

  it('Beta fill with every key → ready snapshot, fields copied', async () => {
    const r = await post(`/invoices/${BETA}/fill`, { values: [{ key: 'fields.crm_id', value: 'CRM-20931' }, { key: `placement:${BETA_P}:ral`, value: '35000.00' }] })
    expect(r.status).toBe('ready_for_review'); expect(r.fields).toEqual({ crm_id: 'CRM-20931' }); expect(r.charges[0].amount).toBe('5250.00')
    expect(r.missing).toEqual([]); expect(r.rule_checks.every((c: any) => c.passed)).toBe(true)
    expect(emitted().filter(e => e.type === 'changed').map(e => (e.data as any).resource)).toEqual(['invoices', 'dashboard'])
  })

  it('partial fill keeps blocked and stores current_value', async () => {
    const r = await post(`/invoices/${BETA}/fill`, { values: [{ key: 'fields.crm_id', value: 'CRM-1' }] })
    expect(r.status).toBe('blocked'); expect(r.missing.find((m: any) => m.key === 'fields.crm_id').current_value).toBe('CRM-1')
  })

  it('unknown fill key → 422', async () => { expect((await postRaw(`/invoices/${BETA}/fill`, { values: [{ key: 'nope', value: 'x' }] })).status).toBe(422) })

  it('send blocked invoice → 409 wrong_state', async () => { expect((await postRaw(`/invoices/${BETA}/send`)).status).toBe(409) })

  it('send Gamma → queued then issued + invoice_sent', async () => {
    expect((await post(`/invoices/${GAMMA}/send`)).delivery.status).toBe('queued')
    await vi.advanceTimersByTimeAsync(1500)
    expect((await get(`/invoices/${GAMMA}`)).status).toBe('issued'); expect(emitted()).toContainEqual(expect.objectContaining({ type: 'notification', data: expect.objectContaining({ kind: 'invoice_sent' }) }))
    expect(emitted()).toContainEqual(expect.objectContaining({
      type: 'notification',
      data: expect.objectContaining({
        kind: 'invoice_sent',
        payload: expect.objectContaining({ invoice_id: GAMMA, client_id: GAMMA_C, client_name: 'Gamma Srl', number: '2026/0043', error: null }),
      }),
    }))
  })

  it('send without agency email → 422', async () => {
    testDb().settings.agency_email = null
    const r = await postRaw(`/invoices/${DELTA}/send`); expect(r.status).toBe(422)
    expect((await r.json()).error.details).toEqual(['agency_email_missing'])
  })

  it('a queued delivery refuses a second send (409 send_in_progress)', async () => {
    await post(`/invoices/${GAMMA}/send`)
    expect((await postRaw(`/invoices/${GAMMA}/send`)).status).toBe(409)
  })

  it('a scripted send failure stays ready and emits invoice_send_failed', async () => {
    const gamma = testDb().scenarios[GAMMA]!
    gamma.next.afterSendFailed = {
      ...gamma.next.afterSendQueued!,
      delivery: { status: 'failed', to: 'fatture@agency.example', cc: ['amministrazione@gamma.example'], attempted_at: '2026-12-14T11:00:00Z', sent_at: null, error: 'SMTP refused' },
    }
    gamma.sendOutcome = 'fail'
    await post(`/invoices/${GAMMA}/send`)
    await vi.advanceTimersByTimeAsync(1500)
    const after = await get(`/invoices/${GAMMA}`)
    expect(after.status).toBe('ready_for_review')
    expect(after.delivery.status).toBe('failed')
    expect(emitted()).toContainEqual(expect.objectContaining({
      type: 'notification',
      data: expect.objectContaining({ kind: 'invoice_send_failed', payload: expect.objectContaining({ invoice_id: GAMMA, number: null, error: 'SMTP refused' }) }),
    }))
  })

  it('rules save unblocks Acme', async () => {
    await put(`/clients/${ACME}/rules`, { rules: [], template_id: null })
    expect((await get(`/invoices/${ACME_INV}`)).status).toBe('ready_for_review')
  })

  it('courtesy copies without email → 422', async () => {
    expect((await putRaw(`/clients/${BETA_C}/rules`, { rules: [{ type: 'courtesy_copies', emails: [] }] })).status).toBe(422)
  })

  it('billing run replays canned run and refuses a second', async () => {
    expect((await post('/billing-runs')).status).toBe('queued'); expect((await postRaw('/billing-runs')).status).toBe(409)
    await vi.advanceTimersByTimeAsync(2000)
    expect((await get('/billing-runs')).items[0]).toMatchObject({ status: 'completed', counts: { created: 2 } })
    expect(testDb().scenarios[INV_R1].current.status).toBe('blocked')
    expect(testDb().scenarios[INV_R2].current.status).toBe('ready_for_review')
    expect(emitted()).toContainEqual(expect.objectContaining({
      type: 'notification',
      data: expect.objectContaining({ kind: 'billing_run_completed', payload: expect.objectContaining({ billing_run_id: RUN_2, trigger: 'manual', counts: expect.objectContaining({ created: 2 }) }) }),
    }))
    expect(emitted().filter(e => e.type === 'changed').map(e => (e.data as any).resource)).toEqual(['invoices', 'dashboard', 'billing_runs'])
  })

  it('charge edit not scripted → 409 mock_not_scripted', async () => {
    expect((await putRaw(`/invoices/${BETA}/charges/${BETA_CH}`, { description: 'x', amount: '1.00', audit_reason: 'r' })).status).toBe(409)
  })

  it('Delta charge add is scripted: manual line, new total', async () => {
    const r = await post(`/invoices/${DELTA}/charges`, { description: 'Additional consulting', amount: '200.00', audit_reason: 'Client-approved extra work' })
    expect(r.status).toBe('ready_for_review')
    expect(r.charges).toHaveLength(3)
    expect(r.charges[2]).toMatchObject({ source: 'manual', description: 'Additional consulting', amount: '200.00' })
    expect(r.total).toBe('7100.00')
  })

  // ------------------------------------------------------- list filters
  it('GET /invoices filters and paginates over the fixtures', async () => {
    expect((await get('/invoices?status=blocked')).total).toBe(2)
    expect((await get('/invoices?overdue=true')).total).toBe(1)
    expect((await get('/invoices?has_missing=true')).total).toBe(2)
    expect((await get('/invoices?q=beta')).total).toBe(1)
    expect((await get('/invoices?delivery_status=failed')).total).toBe(1)
    expect((await get(`/invoices?client_id=${BETA_C}`)).total).toBe(1)
    const page = await get('/invoices?limit=2&offset=0')
    expect(page.total).toBe(6)
    expect(page.items).toHaveLength(2)
    expect(page.items.every((i: any) => i.charges === undefined)).toBe(true) // lists omit charges
    const single = await get(`/invoices/${BETA}`)
    expect(single.charges).toHaveLength(1) // single-invoice responses include them
  })

  it('the list orders open invoices first, stable by fixture order', async () => {
    const page = await get('/invoices')
    expect(page.items.map((i: any) => i.status)).toEqual(['blocked', 'blocked', 'ready_for_review', 'ready_for_review', 'issued', 'paid'])
  })

  // ------------------------------------------------------- delete / flags
  it('delete a blocked invoice, then it is 404; issued refuses', async () => {
    expect((await fetch(`/invoices/${OMEGA}`, { method: 'DELETE' })).status).toBe(409) // issued: wrong_state
    expect((await fetch(`/invoices/${ACME_INV}`, { method: 'DELETE' })).status).toBe(204)
    expect((await fetch(`/invoices/${ACME_INV}`)).status).toBe(404)
  })

  it('mark-paid on a non-issued invoice → 409 wrong_state', async () => {
    expect((await postRaw(`/invoices/${BETA}/mark-paid`, { paid_at: '2026-12-14' })).status).toBe(409)
  })

  it('mark-paid Omega then mark-unpaid restores issued', async () => {
    const paid = await post(`/invoices/${OMEGA}/mark-paid`, { paid_at: '2026-12-14' })
    expect(paid.status).toBe('paid'); expect(paid.paid_at).toBe('2026-12-14'); expect(paid.overdue).toBe(false)
    const back = await post(`/invoices/${OMEGA}/mark-unpaid`)
    expect(back.status).toBe('issued'); expect(back.paid_at).toBeNull()
  })

  it('PATCH stores the submitted notes, PO and audit_reason', async () => {
    const res = await fetch(`${API}/invoices/${OMEGA}`, { method: 'PATCH', headers: CT, body: JSON.stringify({ notes: 'Promised a bank transfer.', po_number: 'PO-77', audit_reason: 'Customer call' }) })
    expect(res.status).toBe(200)
    const r = await res.json()
    expect(r.notes).toBe('Promised a bank transfer.')
    expect(r.po_number).toBe('PO-77')
    expect(r.audit_reason).toBe('Customer call')
    expect((await get(`/invoices/${OMEGA}`)).notes).toBe('Promised a bank transfer.')
  })

  // ------------------------------------------------------- reset guards
  it('a reset cancels a pending send: the fresh invoice keeps its reset state', async () => {
    await post(`/invoices/${GAMMA}/send`)   // delivery queued; the 1.5 s outcome is scheduled
    resetDb()                                // "Reset mock data": a fresh seed, a new epoch
    await vi.advanceTimersByTimeAsync(1500)
    const after = await get(`/invoices/${GAMMA}`)
    expect(after.status).toBe('ready_for_review')
    expect(after.delivery.status).toBe('failed')  // the seed's state, not flipped to issued
    expect(emitted().some(e => e.type === 'notification')).toBe(false) // no invoice_sent
    expect(emitted().some(e => e.type === 'changed')).toBe(false)
  })

  it('run timers from before a reset do not touch the next run', async () => {
    await post('/billing-runs')                        // t=0: the first replay (old epoch)
    await vi.advanceTimersByTimeAsync(400)
    resetDb()                                          // t=400: fresh seed, new epoch, RUN-2 gone
    await post('/billing-runs')                        // t=400: the second replay, same literal id
    await vi.advanceTimersByTimeAsync(400)             // t=800: the FIRST run's 800 ms timer fires
    expect((await get('/billing-runs')).items[0].status).toBe('queued') // no early running
    expect(testDb().scenarios[INV_R1]).toBeUndefined()
    await vi.advanceTimersByTimeAsync(400)             // t=1200: the new run's own 800 ms
    expect((await get('/billing-runs')).items[0].status).toBe('running')
    await vi.advanceTimersByTimeAsync(800)             // t=2000: the FIRST run's 2 s timer fires
    expect((await get('/billing-runs')).items[0].status).toBe('running') // no early completion
    expect(testDb().scenarios[INV_R1]).toBeUndefined()
    await vi.advanceTimersByTimeAsync(400)             // t=2400: the new run's own 2 s
    expect((await get('/billing-runs')).items[0]).toMatchObject({ status: 'completed', counts: { created: 2 } })
    expect((await get('/invoices')).total).toBe(8)     // R1/R2 added exactly once
    expect(emitted().filter(e => e.type === 'notification')).toHaveLength(1) // one billing_run_completed
    expect(emitted().filter(e => e.type === 'changed').map(e => (e.data as any).resource)).toEqual(['invoices', 'dashboard', 'billing_runs'])
  })

  // ------------------------------------------------------- dashboard
  it('dashboard counts scenarios and copies the real import totals', async () => {
    real({
      '/imports': (u: URL) => u.searchParams.get('needs_action') === 'true'
        ? { items: [], total: 3 }
        : u.searchParams.get('status') === 'processing' ? { items: [], total: 2 } : { items: [], total: 0 },
      // Like the REAL Go API: only q would be honoured — rules_missing is ignored here.
      '/clients': (u: URL) => {
        const all = ['r1', 'r2', 'r3'].map(realClientRow)
        const limit = Math.min(Number(u.searchParams.get('limit') ?? '50'), 200)
        const offset = Number(u.searchParams.get('offset') ?? '0')
        return { items: all.slice(offset, offset + limit), total: all.length }
      },
    })
    // One real client configured through db.rules: both the dashboard and
    // the clients filter must drop it from the unconfigured count.
    testDb().rules['r1'] = { client_id: 'r1', configured: true, template_id: null, rules: [], updated_at: t } satisfies RuleSet

    const d = await get('/dashboard')
    expect(d.invoices).toMatchObject({ blocked: 2, ready_for_review: 2, issued_unpaid: 1, overdue: 1, send_failed: 1, unpaid_total: '42100.00', overdue_total: '9400.00' })
    expect(d.imports_needs_action).toBe(3)
    expect(d.imports_running).toBe(2)
    expect(d.clients_rules_missing).toBe(3) // r2 + r3 real unconfigured + the fixture Acme
    const missing = await get('/clients?rules_missing=true&limit=50&offset=0')
    expect(missing.total).toBe(3)
    expect(d.clients_rules_missing).toBe(missing.total) // the dashboard equals the Clients page's number
    expect(d.last_billing_run).toMatchObject({ status: 'completed', trigger: 'import_commit' })
  })

  it('dashboard degrades to zeros with the backend down', async () => {
    const d = await get('/dashboard')
    expect(d.imports_needs_action).toBe(0)
    expect(d.imports_running).toBe(0)
    expect(d.clients_rules_missing).toBe(1) // the fixture Acme only
  })

  // ------------------------------------------------------- rules / templates / settings
  it('GET rules serves the seed and the unconfigured default', async () => {
    expect(await get(`/clients/${BETA_C}/rules`)).toMatchObject({ configured: true, rules: expect.anything() })
    expect((await get(`/clients/${BETA_C}/rules`)).rules).toHaveLength(4)
    expect(await get(`/clients/${ACME}/rules`)).toEqual({ client_id: ACME, configured: false, template_id: null, rules: [], updated_at: null })
  })

  it('rule-types lists the palette with max_per_client', async () => {
    const types = await get('/rule-types')
    expect(types.items.map((t: any) => t.type)).toEqual(['courtesy_copies', 'require_external_id', 'payment_terms', 'billing_date', 'require_po'])
    expect(types.items.find((t: any) => t.type === 'require_external_id').max_per_client).toBe(3)
    expect(types.items.filter((t: any) => t.max_per_client === 1)).toHaveLength(4)
  })

  it('templates CRUD, in_use guard, catalog and sample preview', async () => {
    const list = await get('/invoice-templates')
    expect(list.total).toBe(2)
    expect(list.items.find((t: any) => t.is_default).name).toBe('Standard invoice')
    // delete the default → 409 in_use; delete the unused one → 204
    const deflt = list.items.find((t: any) => t.is_default)!
    const spare = list.items.find((t: any) => !t.is_default)!
    expect((await fetch(`${API}/invoice-templates/${deflt.id}`, { method: 'DELETE' })).status).toBe(409)
    expect((await fetch(`${API}/invoice-templates/${spare.id}`, { method: 'DELETE' })).status).toBe(204)
    expect((await get('/invoice-templates')).total).toBe(1)
    // create → first-is-default is already taken, so is_default stays false
    const created = await (await fetch(`${API}/invoice-templates`, { method: 'POST', headers: CT, body: JSON.stringify({ name: 'Trial', body_html: '<p><span data-field="client.name"></span></p>', fields: [{ key: 'crm_id', label: 'CRM id', input: 'text', required: true }] }) })).json()
    expect(created.is_default).toBe(false)
    expect((await get('/invoice-templates')).total).toBe(2)
    // catalog + sample preview (no invoice_id)
    const catalog = await get('/invoice-templates/catalog')
    expect(catalog.items.some((c: any) => c.key === 'charges' && c.kind === 'block')).toBe(true)
    const preview = await post('/invoice-templates/preview', { body_html: '<p><span data-field="client.name"></span> <span data-field="fields.crm_id"></span></p>', fields: [{ key: 'crm_id', label: 'CRM id', input: 'text', required: true }] })
    expect(preview.html).toBe('<p>Acme S.p.A. [CRM id]</p>')
    // preview with invoice_id → that fixture's pre-written HTML
    const withInvoice = await post('/invoice-templates/preview', { body_html: '<p>whatever</p>', invoice_id: BETA })
    expect(withInvoice.html).toBe(testDb().scenarios[BETA]!.previewHtml)
  })

  it('settings GET and PUT', async () => {
    expect(await get('/settings')).toMatchObject({ agency_name: 'Gyver Recruiting', agency_email: 'fatture@agency.example' })
    const saved = await put('/settings', { agency_name: 'Gyver Recruiting Srl', agency_email: 'fatture2@agency.example', agency_address: 'Via Roma 1' })
    expect(saved).toMatchObject({ agency_name: 'Gyver Recruiting Srl', agency_address: 'Via Roma 1', updated_at: expect.any(String) })
    expect((await get('/settings')).agency_email).toBe('fatture2@agency.example')
  })

  it('invoice preview serves the pre-written HTML; pdf answers application/pdf', async () => {
    const res = await fetch(`/invoices/${BETA}/preview`)
    expect(res.status).toBe(200)
    expect(res.headers.get('content-type')).toContain('text/html')
    expect(await res.text()).toBe(testDb().scenarios[BETA]!.previewHtml)
    const pdf = await fetch(`/invoices/${BETA}/pdf`)
    expect(pdf.status).toBe(200)
    expect(pdf.headers.get('content-type')).toBe('application/pdf')
    expect((await pdf.text()).startsWith('%PDF-')).toBe(true)
  })

  it('every mock-owned path answers its own preflight', async () => {
    const res = await fetch(`/invoices/${BETA}/send`, {
      method: 'OPTIONS',
      headers: { origin: 'http://localhost:3000', 'access-control-request-method': 'POST', 'access-control-request-headers': 'content-type' },
    })
    expect(res.status).toBe(204)
    expect(res.headers.get('access-control-allow-origin')).toBe('http://localhost:3000')
    expect(res.headers.get('access-control-allow-methods')).toContain('POST')
    expect(res.headers.get('access-control-allow-headers')).toBe('content-type')
  })
})
