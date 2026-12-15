import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { resetDb, saveDb, testDb } from '../../app/mocks/db'
import { resumeBillingRun } from '../../app/mocks/handlers/billingRuns'
import { INV_R1, INV_R2 } from '../../app/mocks/fixtures/invoices'
import { run2Queued } from '../../app/mocks/fixtures/runs'

/**
 * A reload destroys the page that owned the billing-run timers, so the mock
 * resumes the scripted replay for a run the persisted db still shows as
 * queued/running. The fresh page must see the same queued → running →
 * completed lifecycle (and the two run invoices) it would have seen without
 * the reload.
 */

const deps = {
  realFetch: async () => new Response(null, { status: 404 }),
  db: testDb,
}

beforeEach(() => {
  localStorage.clear()
  resetDb()
  vi.useFakeTimers()
})

afterEach(() => {
  vi.useRealTimers()
})

describe('resumeBillingRun', () => {
  it('continues a queued run left by the previous page', async () => {
    const db = testDb()
    db.runs.unshift({ ...run2Queued })
    saveDb(db)

    resumeBillingRun(deps)
    await vi.advanceTimersByTimeAsync(799)
    expect(testDb().runs[0]!.status).toBe('queued')
    await vi.advanceTimersByTimeAsync(1)
    expect(testDb().runs[0]!.status).toBe('running')
    await vi.advanceTimersByTimeAsync(1200)
    expect(testDb().runs[0]).toMatchObject({ status: 'completed', counts: { created: 2 } })
    expect(testDb().scenarios[INV_R1]).toBeDefined()
    expect(testDb().scenarios[INV_R2]).toBeDefined()
  })

  it('completes a run that was already running when the page reloaded', async () => {
    const db = testDb()
    db.runs.unshift({ ...run2Queued, status: 'running', started_at: '2026-12-14T08:00:00.800Z' })
    saveDb(db)

    resumeBillingRun(deps)
    await vi.advanceTimersByTimeAsync(2000)
    expect(testDb().runs[0]!.status).toBe('completed')
    expect(testDb().scenarios[INV_R1]).toBeDefined()
  })

  it('does nothing when the newest run is terminal', async () => {
    resumeBillingRun(deps)
    await vi.advanceTimersByTimeAsync(5000)
    expect(testDb().runs).toHaveLength(1)
    expect(testDb().runs[0]!.status).toBe('completed')
    expect(testDb().scenarios[INV_R1]).toBeUndefined()
  })
})
