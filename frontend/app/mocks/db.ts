import type { BillingRun, Client, Invoice, InvoiceTemplate, Notification, RuleSet, Settings } from '~/types'
import { fixtureClients } from './fixtures/clients'
import { DB_VERSION, readPersisted, writePersisted } from './persist'

/** Where an invoice goes after a user action — the only transitions the mocks know. */
export type ScenarioStep = 'afterFill' | 'afterRules' | 'afterSendQueued' | 'afterSend' | 'afterSendFailed' | 'afterChargeAdd'

/** One scripted invoice: its current state and the pre-written next states. */
export interface Scenario {
  current: Invoice
  next: Partial<Record<ScenarioStep, Invoice>>
  sendOutcome?: 'ok' | 'fail'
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
 * The seed: the six fixture clients, empty everything else, and agency
 * settings that already carry the address invoices are sent to.
 */
export function defaultSeed(): MockDb {
  return {
    scenarios: {},
    clients: Object.fromEntries(structuredClone(fixtureClients).map(c => [c.id, c])),
    rules: {},
    templates: {},
    runs: [],
    notifications: [],
    processedImports: [],
    settings: {
      agency_name: 'Gyver Recruiting',
      agency_email: 'fatture@agency.example',
      agency_address: null,
      agency_vat_number: null,
      logo_data_url: null,
      updated_at: null,
    },
  }
}

/** A private deep copy of the seed: mutating the db never touches the seed or the fixtures. */
export function createDb(seed: MockDb): MockDb {
  return structuredClone(seed)
}

/** Reads the persisted db; missing, corrupt or version-mismatched storage falls back to a fresh seed. */
export function loadDb(): MockDb {
  const persisted = readPersisted()
  if (persisted && persisted.v === DB_VERSION && isMockDb(persisted.db)) return persisted.db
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
