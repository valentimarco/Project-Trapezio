import { describe, expect, it } from 'vitest'
import {
  entityLinks,
  needsRules,
  newClientsNeedingRules,
  reasonCode,
  reportTotals,
} from '../../app/utils/report'
import type { Client } from '../../app/types'

/**
 * The import report's pure helpers (brief Task 13): the created clients
 * still missing rules, the counts cards, the entity links and the
 * `code: explanation` split of a not-imported reason.
 */

function cl(id: string, rules: boolean | undefined = false): Client {
  return {
    id,
    name: `Client ${id}`,
    fee_percentage: '10.00',
    billing_config: {},
    rules_configured: rules,
    template_id: null,
    created_by_import_id: null,
    created_at: '2026-12-14T10:00:00Z',
    updated_at: '2026-12-14T10:00:00Z',
  } as unknown as Client
}

type Report = Parameters<typeof reportTotals>[0]

describe('newClientsNeedingRules', () => {
  it('only created clients that still miss rules, in report order', () => {
    expect(newClientsNeedingRules(['c3', 'c1', 'c2'], [cl('c1'), cl('c3'), cl('c9')]).map(c => c.id)).toEqual(['c3', 'c1'])
  })

  it('ignores duplicate created ids and keeps each client once', () => {
    expect(newClientsNeedingRules(['c1', 'c2', 'c1', 'c2'], [cl('c1'), cl('c2')]).map(c => c.id)).toEqual(['c1', 'c2'])
  })

  it('ignores created ids that are not in the missing list', () => {
    expect(newClientsNeedingRules(['c3', 'c1'], [cl('c1')]).map(c => c.id)).toEqual(['c1'])
    expect(newClientsNeedingRules(['c9'], [cl('c1')])).toEqual([])
  })

  it('handles empty inputs', () => {
    expect(newClientsNeedingRules([], [])).toEqual([])
    expect(newClientsNeedingRules([], [cl('c1')])).toEqual([])
    expect(newClientsNeedingRules(['c1'], [])).toEqual([])
  })
})

describe('needsRules', () => {
  it('treats only an explicit true as configured', () => {
    expect(needsRules(cl('c1', true))).toBe(false)
    expect(needsRules(cl('c1', false))).toBe(true)
    expect(needsRules(cl('c1', undefined))).toBe(true)
  })
})

describe('reportTotals', () => {
  it('maps a full report to the counts cards', () => {
    const report: Report = {
      counts: {
        total_records: 10,
        committed_records: 4,
        blocked_records: 2,
        dropped_records: 1,
        rows_not_ready: { needs_review: 0, error: 1, skipped: 3 },
      },
    }
    expect(reportTotals(report)).toEqual([
      { label: 'committed', value: 4, tone: 'success' },
      { label: 'blocked', value: 2, tone: 'warning' },
      { label: 'dropped', value: 1, tone: 'neutral' },
      { label: 'needs review', value: 0, tone: 'warning' },
      { label: 'error', value: 1, tone: 'error' },
      { label: 'skipped', value: 3, tone: 'neutral' },
    ])
  })

  it('omits dropped when it is zero and tolerates missing keys', () => {
    expect(reportTotals({ counts: { committed_records: 4, dropped_records: 0 } })).toEqual([
      { label: 'committed', value: 4, tone: 'success' },
    ])
  })

  it('is empty for an empty report', () => {
    expect(reportTotals({})).toEqual([])
    expect(reportTotals(undefined)).toEqual([])
    expect(reportTotals({ counts: {} })).toEqual([])
  })
})

describe('entityLinks', () => {
  it('links clients and candidates, and nothing for account managers', () => {
    expect(entityLinks('clients', 'c1')).toBe('/clients/c1')
    expect(entityLinks('candidates', 'm1')).toBe('/candidates?edit=m1')
    expect(entityLinks('account_managers', 'a1')).toBeUndefined()
  })
})

describe('reasonCode', () => {
  it('splits "code: explanation" at the first colon', () => {
    expect(reasonCode('end_before_start: start 2026-06-01 > end 2026-05-01 (database)')).toEqual({
      code: 'end_before_start',
      text: 'start 2026-06-01 > end 2026-05-01 (database)',
    })
  })

  it('returns the whole reason as text when there is no code', () => {
    expect(reasonCode('already invoiced')).toEqual({ code: '', text: 'already invoiced' })
    expect(reasonCode('')).toEqual({ code: '', text: '' })
  })
})
