import { beforeEach, describe, expect, it } from 'vitest'
import { advance, createDb, defaultSeed, loadDb, resetDb, saveDb, testDb } from '../../app/mocks/db'
import type { MockDb, ScenarioStep } from '../../app/mocks/db'
import { INV_B } from '../../app/mocks/fixtures/invoices'
import type { Invoice } from '../../app/types'

const t = '2026-12-13T10:00:00Z'

/**
 * A full billing `Invoice`, every field a literal (the mock only ever
 * swaps such pre-written snapshots); `over` overrides the fields a
 * scenario cares about.
 */
function inv(id: string, status: Invoice['status'], over: Partial<Invoice> = {}): Invoice {
  return {
    id,
    client_id: '00000000-0000-7000-8000-000000000002',
    client_name: 'Beta Srl',
    number: null,
    kind: 'placement',
    status,
    billing_date: '2026-03-01',
    due_date: '2026-04-15',
    period_start: null,
    period_end: null,
    po_number: null,
    template_id: null,
    fields: {},
    missing: [],
    rule_checks: [],
    delivery: { status: 'not_sent', to: null, cc: [], attempted_at: null, sent_at: null, error: null },
    issued_at: null,
    paid_at: null,
    overdue: false,
    notes: null,
    audit_reason: null,
    import_job_id: null,
    billing_run_id: null,
    total: '0.00',
    calculated_at: null,
    created_at: t,
    updated_at: t,
    ...over,
  }
}

/** The seed with one scenario under `scenarios[id]`. */
function seedWith(s: { id: string; current: Invoice; next: Partial<Record<ScenarioStep, Invoice>> }): MockDb {
  const db = defaultSeed()
  db.scenarios[s.id] = { current: s.current, next: s.next }
  return db
}

/** The ruling's `seed()` for the brief's persist test: the default seed. */
const seed = defaultSeed

describe('mock db', () => {
  beforeEach(() => {
    localStorage.clear()
    resetDb()
  })

  it('advance swaps the pre-written snapshot', () => {
    const db = createDb(seedWith({ id: 'v1', current: inv('v1', 'blocked'), next: { afterFill: inv('v1', 'ready_for_review') } }))
    expect(advance(db, 'v1', 'afterFill')?.status).toBe('ready_for_review')
    expect(db.scenarios.v1!.current.status).toBe('ready_for_review')
  })

  it('advance without snapshot returns null and keeps state', () => {
    const db = createDb(seedWith({ id: 'v1', current: inv('v1', 'blocked'), next: {} }))
    expect(advance(db, 'v1', 'afterFill')).toBeNull()
    expect(db.scenarios.v1!.current.status).toBe('blocked')
  })

  it('advance for an unknown invoice returns null', () => {
    const db = createDb(seed())
    expect(advance(db, 'nope', 'afterFill')).toBeNull()
  })

  it('persist roundtrip', () => {
    const db = createDb(seed())
    saveDb(db)
    expect(loadDb()).toEqual(db)
  })

  it('loadDb falls back to the default seed on corrupt JSON', () => {
    localStorage.setItem('gyver.mock.db.v1', 'not json at all')
    expect(loadDb()).toEqual(defaultSeed())
  })

  it('loadDb falls back to the default seed on a mismatching version', () => {
    localStorage.setItem('gyver.mock.db.v1', JSON.stringify({ v: 99, db: defaultSeed() }))
    expect(loadDb()).toEqual(defaultSeed())
  })

  it('a persisted Task-6 blob (v1, empty scenarios) is ignored: the seed with its scenarios loads', () => {
    // What a browser that ran Task 6 has in storage: the old version, an
    // empty scenarios object that would pass isMockDb. The version bump
    // must reject it, or every billing page starts empty until a manual
    // reset.
    localStorage.setItem('gyver.mock.db.v1', JSON.stringify({
      v: 1,
      db: {
        scenarios: {},
        clients: {},
        rules: {},
        templates: {},
        runs: [],
        notifications: [],
        processedImports: [],
        settings: { agency_name: 'Old agency', agency_email: 'old@agency.example', agency_address: null, agency_vat_number: null, logo_data_url: null, updated_at: null },
      },
    }))
    const db = loadDb()
    expect(Object.keys(db.scenarios)).toHaveLength(6)
    expect(db.scenarios[INV_B]!.current).toMatchObject({ status: 'blocked', total: '0.00' })
    expect(db.settings.agency_email).toBe('fatture@agency.example')
  })

  it('loadDb adds a seeded template a saved db does not have yet, keeping the saved ones', () => {
    const saved = defaultSeed()
    const [firstId] = Object.keys(saved.templates)
    const dropped = Object.keys(saved.templates).find(id => id !== firstId)!
    delete saved.templates[dropped]
    saved.templates[firstId!]!.name = 'Renamed by the user'
    localStorage.setItem('gyver.mock.db.v1', JSON.stringify({ v: 2, db: saved }))
    const db = loadDb()
    expect(Object.keys(db.templates)).toHaveLength(3)
    expect(db.templates[dropped]).toBeDefined()
    expect(db.templates[firstId!]!.name).toBe('Renamed by the user')
  })

  it('loadDb falls back to the default seed on a structurally wrong payload at the current version', () => {
    localStorage.setItem('gyver.mock.db.v1', JSON.stringify({ v: 2, db: { scenarios: {} } }))
    expect(loadDb().settings.agency_email).toBe('fatture@agency.example')
  })

  it('loadDb ignores an old-version (v1) payload even when structurally valid', () => {
    const old = defaultSeed()
    old.settings.agency_email = 'old@agency.example'
    localStorage.setItem('gyver.mock.db.v1', JSON.stringify({ v: 1, db: old }))
    const db = loadDb()
    expect(db.settings.agency_email).toBe('fatture@agency.example')
    expect(Object.keys(db.scenarios)).toHaveLength(6)
  })

  it('resetDb restores the seed and persists it', () => {
    const db = testDb()
    db.notifications.push({ id: 'x', kind: 'completed', import_job_id: null, title: 't', payload: {}, read_at: null, created_at: t })
    db.clients['00000000-0000-7000-8000-000000000001']!.name = 'Renamed'
    resetDb()
    expect(testDb().notifications).toEqual([])
    expect(testDb().clients['00000000-0000-7000-8000-000000000001']!.name).toBe('Acme S.p.A.')
    expect(loadDb()).toEqual(defaultSeed())
  })

  it('createDb deep-clones the seed', () => {
    const seedDb = seedWith({ id: 'v1', current: inv('v1', 'blocked'), next: {} })
    const db = createDb(seedDb)
    db.scenarios.v1!.current.status = 'ready_for_review'
    expect(seedDb.scenarios.v1!.current.status).toBe('blocked')
  })

  it('the default seed holds the six fixture clients, their scenarios, rules, templates, the past run and the agency settings', () => {
    const db = defaultSeed()
    expect(Object.keys(db.clients)).toHaveLength(6)
    expect(db.clients['00000000-0000-7000-8000-000000000001']).toMatchObject({ name: 'Acme S.p.A.', rules_configured: false })
    expect(db.clients['00000000-0000-7000-8000-000000000002']).toMatchObject({ name: 'Beta Srl', rules_configured: true })
    expect(db.settings).toEqual({
      agency_name: 'Gyver Recruiting',
      agency_email: 'fatture@agency.example',
      agency_address: null,
      agency_vat_number: null,
      logo_data_url: null,
      updated_at: null,
    })
    expect(db.processedImports).toEqual([])
    // Task 7's growth: the six scripted scenarios (Beta's blocked one here),
    // five configured rule sets (Acme has none), three templates, RUN-1.
    expect(Object.keys(db.scenarios)).toHaveLength(6)
    expect(db.scenarios[INV_B]!.current).toMatchObject({ status: 'blocked', total: '0.00' })
    expect(Object.keys(db.rules)).toHaveLength(5)
    expect(Object.values(db.rules).every(r => r.configured)).toBe(true)
    expect(Object.keys(db.templates)).toHaveLength(3)
    expect(db.runs).toHaveLength(1)
    expect(db.runs[0]).toMatchObject({ status: 'completed', trigger: 'import_commit' })
  })
})
