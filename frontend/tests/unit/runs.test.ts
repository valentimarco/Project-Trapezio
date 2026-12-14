import { describe, expect, it } from 'vitest'
import type { BillingRun } from '../../app/types'
import { formatDateTime } from '../../app/utils/format'
import { isRunActive, runSummary, shouldPoll } from '../../app/utils/runs'

/**
 * The billing-run helpers behind "Calculate now": whether a run is still
 * going, how long the safety poll may last, and the one-line summary the
 * invoices navbar shows. Pure — the component owns the timers.
 */

/** A completed manual run; every test overrides what it reads. */
function run(over: Partial<BillingRun> = {}): BillingRun {
  return {
    id: '00000000-0000-7000-8000-0000000000f2',
    trigger: 'manual',
    status: 'completed',
    import_job_id: null,
    counts: { created: 2, recalculated: 4, unchanged: 3, blocked: 2, ready_for_review: 3 },
    error: null,
    started_at: '2026-12-14T08:00:00.800Z',
    finished_at: '2026-12-14T08:00:02Z',
    created_at: '2026-12-14T08:00:00Z',
    ...over,
  }
}

describe('isRunActive', () => {
  it('is true for queued and running', () => {
    expect(isRunActive(run({ status: 'queued' }))).toBe(true)
    expect(isRunActive(run({ status: 'running' }))).toBe(true)
  })

  it('is false for completed, failed, null and undefined', () => {
    expect(isRunActive(run({ status: 'completed' }))).toBe(false)
    expect(isRunActive(run({ status: 'failed' }))).toBe(false)
    expect(isRunActive(null)).toBe(false)
    expect(isRunActive(undefined)).toBe(false)
  })
})

describe('shouldPoll', () => {
  it('polls an active run before the deadline', () => {
    expect(shouldPoll(run({ status: 'queued' }), 0, 0, 120_000)).toBe(true)
    expect(shouldPoll(run({ status: 'running' }), 0, 119_999, 120_000)).toBe(true)
  })

  it('stops at the deadline', () => {
    expect(shouldPoll(run({ status: 'running' }), 0, 120_000, 120_000)).toBe(false)
    expect(shouldPoll(run({ status: 'queued' }), 0, 120_001, 120_000)).toBe(false)
  })

  it('never polls a terminal or missing run', () => {
    expect(shouldPoll(run({ status: 'completed' }), 0, 1_000, 120_000)).toBe(false)
    expect(shouldPoll(run({ status: 'failed' }), 0, 1_000, 120_000)).toBe(false)
    expect(shouldPoll(null, 0, 1_000, 120_000)).toBe(false)
  })
})

describe('runSummary', () => {
  it('says "No calculation yet" without a run', () => {
    expect(runSummary(null)).toBe('No calculation yet')
    expect(runSummary(undefined)).toBe('No calculation yet')
  })

  it('names the trigger', () => {
    expect(runSummary(run({ trigger: 'manual' }))).toContain('Last run: manual · completed')
    expect(runSummary(run({ trigger: 'import_commit' }))).toContain('Last run: import commit · completed')
    expect(runSummary(run({ trigger: 'schedule' }))).toContain('Last run: daily schedule · completed')
  })

  it('uses finished_at, then started_at, then created_at', () => {
    const finished = run({
      finished_at: '2026-12-14T08:00:02Z',
      started_at: '2026-12-14T08:00:00Z',
      created_at: '2026-12-14T07:00:00Z',
    })
    expect(runSummary(finished)).toBe(`Last run: manual · completed · ${formatDateTime('2026-12-14T08:00:02Z')}`)

    const started = run({ status: 'running', finished_at: null, started_at: '2026-12-14T08:00:00Z' })
    expect(runSummary(started)).toBe(`Last run: manual · running · ${formatDateTime('2026-12-14T08:00:00Z')}`)

    const created = run({ status: 'queued', finished_at: null, started_at: null, created_at: '2026-12-14T08:00:00Z' })
    expect(runSummary(created)).toBe(`Last run: manual · queued · ${formatDateTime('2026-12-14T08:00:00Z')}`)
  })

  it('shows a failed run with its status', () => {
    expect(runSummary(run({ status: 'failed', error: 'boom' })))
      .toBe(`Last run: manual · failed · ${formatDateTime('2026-12-14T08:00:02Z')}`)
  })

  it('formats the timestamp as the UI shows dates', () => {
    expect(formatDateTime('2026-12-14T08:00:02Z')).toBe('14/12/2026 09:00')
  })
})
