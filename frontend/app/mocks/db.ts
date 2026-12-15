import type { BillingRun, Client, Invoice, InvoiceTemplate, Notification, RuleSet, Settings } from '~/types'
import { fixtureClients } from './fixtures/clients'
import { fixtureScenarios } from './fixtures/invoices'
import { fixtureRules } from './fixtures/rules'
import { fixtureRun1 } from './fixtures/runs'
import { fixtureSettings } from './fixtures/settings'
import { fixtureTemplates } from './fixtures/templates'
import { bumpEpoch } from './epoch'
import { DB_VERSION, readPersisted, writePersisted } from './persist'

/** Where an invoice goes after a user action — the only transitions the mocks know. */
export type ScenarioStep = 'afterFill' | 'afterRules' | 'afterSendQueued' | 'afterSend' | 'afterSendFailed' | 'afterChargeAdd'

/** One scripted invoice: its current state and the pre-written next states. */
export interface Scenario {
  current: Invoice
  next: Partial<Record<ScenarioStep, Invoice>>
  sendOutcome?: 'ok' | 'fail'
  /**
   * The literal HTML `GET /invoices/{id}/preview` (and the template
   * preview with `invoice_id`) serves — the invoice rendered with its
   * template, written by hand like every other fixture value.
   */
  previewHtml?: string
  /**
   * Built by `POST /invoices`; the generic fill and send handlers compute
   * its next state instead of replaying snapshots.
   */
  created?: boolean
}

/**
 * The whole mock state (the design's rule: nothing in it is ever
 * computed — snapshots are written by hand, mutations swap them in).
 *
 * `clients` holds one representation: full `Client` objects. The six
 * fixture ids are seeded from `fixtureClients`; a real client gets an
 * entry lazily, and only when the bridge must record
 * `created_by_import_id` for it — a full copy, with name/fee taken from
 * the real response and the other decoration fields stripped (a body
 * fetched through the worker is already decorated and must never freeze
 * them). `db.rules` is the single source of truth for
 * `rules_configured` and `template_id` (the fixture entries are the
 * default for fixture ids until a rules save writes an entry); a real
 * client with neither a rules entry nor an overlay entry is simply
 * undecorated (not configured, no template, not created by an import).
 */
export interface MockDb {
  scenarios: Record<string, Scenario>
  clients: Record<string, Client>
  rules: Record<string, RuleSet>
  templates: Record<string, InvoiceTemplate>
  settings: Settings
  runs: BillingRun[]
  notifications: Notification[]
  processedImports: string[]
  /**
   * Roles of placements created through the mock, keyed by placement id.
   * The real backend does not know roles yet, so they live only in this
   * overlay; real placements created before roles existed have none.
   */
  placementRoles?: Record<string, string>
}

/** A structural guard: is this parsed JSON usable as a `MockDb`? */
function isMockDb(v: unknown): v is MockDb {
  if (typeof v !== 'object' || v === null) return false
  const d = v as Record<string, unknown>
  for (const k of ['scenarios', 'clients', 'rules', 'templates'] as const) {
    if (typeof d[k] !== 'object' || d[k] === null || Array.isArray(d[k])) return false
  }
  if (!Array.isArray(d.runs) || !Array.isArray(d.notifications) || !Array.isArray(d.processedImports)) return false
  return typeof d.settings === 'object' && d.settings !== null
}

/**
 * The seed: the six fixture clients, their scripted invoice scenarios,
 * their rule sets, the two templates, the past billing run RUN-1, and
 * agency settings that already carry the address invoices are sent to.
 * `placementRoles` stays absent until a placement is created by hand.
 */
export function defaultSeed(): MockDb {
  return {
    scenarios: Object.fromEntries(fixtureScenarios.map(s => [s.current.id, structuredClone(s)])),
    clients: Object.fromEntries(structuredClone(fixtureClients).map(c => [c.id, c])),
    rules: Object.fromEntries(fixtureRules.map(r => [r.client_id, structuredClone(r)])),
    templates: Object.fromEntries(fixtureTemplates.map(t => [t.id, structuredClone(t)])),
    runs: [structuredClone(fixtureRun1)],
    notifications: [],
    processedImports: [],
    settings: { ...fixtureSettings },
  }
}

/** A private deep copy of the seed: mutating the db never touches the seed or the fixtures. */
export function createDb(seed: MockDb): MockDb {
  return structuredClone(seed)
}

/**
 * The seam every mock handler factory works through — the same shape
 * the pass-through handlers take (`PassthroughDeps`): `realFetch`
 * performs a request against the real API (the browser default is
 * `req => fetch(bypass(req))`; tests substitute a map-serving fake),
 * `db` returns the live mock db.
 */
export interface MockDeps {
  realFetch: (req: Request) => Promise<Response>
  db: () => MockDb
}

/** Reads the persisted db; missing, corrupt or version-mismatched storage falls back to a fresh seed. */
export function loadDb(): MockDb {
  const persisted = readPersisted()
  if (persisted && persisted.v === DB_VERSION && isMockDb(persisted.db)) {
    // A template added to the fixtures after this browser saved its db would
    // never show up without a reset: add the missing seeded ones, keep the rest.
    for (const template of fixtureTemplates) {
      if (!(template.id in persisted.db.templates)) persisted.db.templates[template.id] = structuredClone(template)
    }
    return persisted.db
  }
  return createDb(defaultSeed())
}

/** Persists the db — called after every mutation. */
export function saveDb(db: MockDb): void {
  writePersisted(db)
}

/** The live, in-memory db the handlers work on; hydrated from storage on first use. Tests mutate and inspect it. */
let liveDb: MockDb | null = null

export function testDb(): MockDb {
  if (!liveDb) liveDb = loadDb()
  return liveDb
}

/** Back to the seed, in memory and in storage — the "Reset mock data" action. */
export function resetDb(): void {
  // A new epoch: every delayed transition scheduled before this point
  // (pending send outcomes, billing run timers) belongs to the old db
  // and must no-op from here on.
  bumpEpoch()
  liveDb = createDb(defaultSeed())
  saveDb(liveDb)
}

/**
 * The only state transition the mocks make: swap in a pre-written
 * snapshot. No snapshot (or no scenario) → null, and nothing changes —
 * the caller decides what that means (a scripted 422, an error).
 */
export function advance(db: MockDb, invoiceId: string, step: ScenarioStep): Invoice | null {
  const scenario = db.scenarios[invoiceId]
  if (!scenario) return null
  const snapshot = scenario.next[step]
  if (!snapshot) return null
  scenario.current = snapshot
  return scenario.current
}
