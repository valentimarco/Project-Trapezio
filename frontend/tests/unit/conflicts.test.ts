import { describe, expect, it, vi } from 'vitest'
import type { ConflictWithOwner, Row } from '../../app/types'
import {
  bulkDecisions,
  commitBlocked,
  commitConfirmation,
  conflictLabel,
  displayValue,
  fetchAllConflicts,
  groupByField,
  optionLabel,
  parseRowPairs,
  sendInChunks,
} from '../../app/utils/conflicts'
import { clampPage } from '../../app/utils/pagination'

/**
 * Review 3's pure helpers: the labels of a conflict (owner, match, record,
 * loaded row), the value shown for a field (`candidate.name` JSON,
 * `account_manager` match ids), the bulk decisions, the defensive paging and
 * the flat `[sheet, row, …]` pairs the source badges read.
 */

function c(over: Partial<ConflictWithOwner> = {}): ConflictWithOwner {
  return {
    id: 'c1',
    kind: 'db_vs_file',
    entity: 'candidate',
    entity_id: null,
    record_seq: null,
    import_match_id: null,
    field: 'candidate.role',
    db_value: null,
    file_value: null,
    options: null,
    chosen_value: null,
    source_rows: [],
    decision: null,
    decided_at: null,
    ...over,
  }
}

const ctx = {
  matchName: (_id: string) => undefined as string | undefined,
  sheetName: (_index: number) => undefined as string | undefined,
}

describe('displayValue', () => {
  it('candidate.name renders First Last', () => {
    expect(displayValue('candidate.name', '{"last_name":"Rossi","first_name":"Mario"}', () => undefined)).toBe('Mario Rossi')
  })

  it('account_manager options render match names', () => {
    expect(displayValue('account_manager', 'M7', id => id === 'M7' ? 'Silvia Guidi' : undefined)).toBe('Silvia Guidi')
  })

  it('account_manager falls back to the raw id when the match is unknown', () => {
    expect(displayValue('account_manager', 'M9', () => undefined)).toBe('M9')
  })

  it('any other field is the raw string', () => {
    expect(displayValue('placement.start_date', '2026-03-01', () => undefined)).toBe('2026-03-01')
    expect(displayValue('candidate.role', 'Tech lead', () => undefined)).toBe('Tech lead')
  })

  it('a null value is a dash', () => {
    expect(displayValue('candidate.role', null, () => undefined)).toBe('—')
  })

  it('candidate.name with invalid JSON is the raw text', () => {
    expect(displayValue('candidate.name', 'Mario Rossi', () => undefined)).toBe('Mario Rossi')
  })

  it('candidate.name keeps the key order irrelevant and tolerates one missing part', () => {
    expect(displayValue('candidate.name', '{"first_name":"Mario","last_name":"Rossi"}', () => undefined)).toBe('Mario Rossi')
    expect(displayValue('candidate.name', '{"first_name":"Mario"}', () => undefined)).toBe('Mario')
    expect(displayValue('candidate.name', '{"age":4}', () => undefined)).toBe('{"age":4}')
  })
})

describe('conflictLabel', () => {
  it('owner label wins', () => {
    expect(conflictLabel(c({ owner: { label: 'Mario Rossi @ Acme S.p.A. · signed 2026-03' } as any }), ctx))
      .toBe('Mario Rossi @ Acme S.p.A. · signed 2026-03')
  })

  it('fallback label for record conflicts', () => {
    expect(conflictLabel(c({ record_seq: 12, source_rows: [0, 34, 0, 35], field: 'placement.start_date' }), { ...ctx, sheetName: () => 'Closing Q1' }))
      .toBe('Record #12 · sheet Closing Q1 row 34')
  })

  it('fallback with loaded row', () => {
    const row = { data: { 'client.name': 'Acme', 'candidate.full_name': { first_name: 'Mario', last_name: 'Rossi' } } } as any
    expect(conflictLabel(c({ record_seq: 12, source_rows: [0, 34] }), { ...ctx, sheetName: () => 'Closing Q1', row }))
      .toBe('Record #12 · sheet Closing Q1 row 34 · Acme · Mario Rossi')
  })

  it('the loaded row can carry first and last name separately', () => {
    const row = { data: { 'candidate.first_name': 'Mario', 'candidate.last_name': 'Rossi' } } as any
    expect(conflictLabel(c({ record_seq: 12, source_rows: [0, 34] }), { ...ctx, sheetName: () => 'Closing Q1', row }))
      .toBe('Record #12 · sheet Closing Q1 row 34 · Mario Rossi')
  })

  it('the loaded row appends only the names it has', () => {
    const row = { data: { 'candidate.first_name': 'Mario', 'candidate.last_name': 'Rossi' } } as any
    expect(conflictLabel(c({ record_seq: 3, source_rows: [1, 9] }), { ...ctx, sheetName: () => 'Q2', row }))
      .toBe('Record #3 · sheet Q2 row 9 · Mario Rossi')
  })

  it('an entity conflict uses the match name', () => {
    expect(conflictLabel(
      c({ import_match_id: 'M1', field: 'client.name', entity: 'client' }),
      { ...ctx, matchName: id => id === 'M1' ? 'Acme S.p.A.' : undefined },
    )).toBe('Acme S.p.A. · client.name')
  })

  it('an entity conflict without a known match falls back to the id', () => {
    expect(conflictLabel(
      c({ import_match_id: 'M9', field: 'client.name', entity: 'client' }),
      ctx,
    )).toBe('Match M9 · client.name')
  })

  it('a record without a sheet name still reads', () => {
    expect(conflictLabel(c({ record_seq: 4, source_rows: [2, 7] }), ctx)).toBe('Record #4 · sheet 2 row 7')
  })
})

describe('groupByField', () => {
  it('groups in first-seen order', () => {
    const groups = groupByField([
      c({ id: 'a', field: 'candidate.role' }),
      c({ id: 'b', field: 'placement.start_date', entity: 'placement' }),
      c({ id: 'c', field: 'candidate.role' }),
    ])
    expect(groups.map(group => group.field)).toEqual(['candidate.role', 'placement.start_date'])
    expect(groups[0]?.items.map(item => item.id)).toEqual(['a', 'c'])
  })

  it('keeps the same field of different entities apart', () => {
    const groups = groupByField([
      c({ id: 'a', entity: 'client', field: 'name' }),
      c({ id: 'b', entity: 'candidate', field: 'name' }),
    ])
    expect(groups).toHaveLength(2)
    expect(groups.map(group => group.entity)).toEqual(['client', 'candidate'])
  })
})

describe('bulkDecisions', () => {
  it('bulk only db_vs_file', () => {
    expect(bulkDecisions([c({ id: 'a', kind: 'db_vs_file' }), c({ id: 'b', kind: 'within_file' })], 'keep_db'))
      .toEqual([{ conflict_id: 'a', decision: 'keep_db' }])
  })

  it('maps take file too', () => {
    expect(bulkDecisions([c({ id: 'a', kind: 'db_vs_file' })], 'take_file'))
      .toEqual([{ conflict_id: 'a', decision: 'take_file' }])
  })

  it('returns an empty list when nothing is db_vs_file', () => {
    expect(bulkDecisions([c({ id: 'b', kind: 'within_file' })], 'keep_db')).toEqual([])
  })
})

describe('fetchAllConflicts', () => {
  it('pages until total', async () => {
    const all = Array.from({ length: 450 }, (_, i) => c({ id: String(i) }))
    const offsets: number[] = []
    const got = await fetchAllConflicts(async (off) => {
      offsets.push(off)
      return { items: all.slice(off, off + 200), total: 450 }
    })
    expect(got).toHaveLength(450)
    expect(offsets).toEqual([0, 200, 400])
  })

  it('total 0 is one call and no items', async () => {
    const offsets: number[] = []
    const got = await fetchAllConflicts(async (off) => {
      offsets.push(off)
      return { items: [], total: 0 }
    })
    expect(got).toEqual([])
    expect(offsets).toEqual([0])
  })

  it('an exact multiple of 200 does not loop forever', async () => {
    const all = Array.from({ length: 600 }, (_, i) => c({ id: String(i) }))
    const offsets: number[] = []
    const got = await fetchAllConflicts(async (off) => {
      offsets.push(off)
      return { items: all.slice(off, off + 200), total: 600 }
    })
    expect(got).toHaveLength(600)
    expect(offsets).toEqual([0, 200, 400])
  })

  it('stops when a page returns fewer items than expected', async () => {
    const offsets: number[] = []
    const got = await fetchAllConflicts(async (off) => {
      offsets.push(off)
      return { items: Array.from({ length: 100 }, (_, i) => c({ id: String(i) })), total: 500 }
    })
    expect(got).toHaveLength(100)
    expect(offsets).toEqual([0])
  })

  it('stops when a lying total would otherwise loop forever', async () => {
    const offsets: number[] = []
    const got = await fetchAllConflicts(async (off) => {
      offsets.push(off)
      return { items: [], total: 10_000 }
    })
    expect(got).toEqual([])
    expect(offsets).toEqual([0])
  })
})

describe('parseRowPairs', () => {
  it('turns the flat pairs into sheet/row objects', () => {
    expect(parseRowPairs([0, 34, 1, 5])).toEqual([
      { sheetIndex: 0, row: 34 },
      { sheetIndex: 1, row: 5 },
    ])
  })

  it('empty and odd input are safe', () => {
    expect(parseRowPairs([])).toEqual([])
    expect(parseRowPairs([0, 34, 1])).toEqual([{ sheetIndex: 0, row: 34 }])
  })
})

describe('optionLabel', () => {
  it('renders a candidate.name option from its JSON', () => {
    expect(optionLabel(
      c({ field: 'candidate.name' }),
      { value: '{"first_name":"Mario","last_name":"Rossi"}', rows: [0, 4] },
      () => undefined,
    )).toBe('Mario Rossi')
  })

  it('renders an account_manager option by its match name', () => {
    expect(optionLabel(
      c({ field: 'account_manager', entity: 'placement' }),
      { value: 'M7', rows: [0, 4] },
      id => id === 'M7' ? 'Silvia Guidi' : undefined,
    )).toBe('Silvia Guidi')
  })
})

describe('displayValue sides', () => {
  const nameFor = (id: string) => id === 'AM1' ? 'Silvia Guidi' : undefined
  const existing = (id: string) => id === 'E1' ? 'Giulia Bianchi' : undefined

  it('a db_vs_file account_manager database value is an existing entity id', () => {
    expect(displayValue('account_manager', 'E1', nameFor, { side: 'db', entityName: existing }))
      .toBe('Giulia Bianchi')
  })

  it('a db side with no entity name falls back to the id', () => {
    expect(displayValue('account_manager', 'E1', nameFor, { side: 'db', entityName: () => undefined }))
      .toBe('E1')
  })

  it('the file side keeps resolving match ids', () => {
    expect(displayValue('account_manager', 'AM1', nameFor, { side: 'file', entityName: existing }))
      .toBe('Silvia Guidi')
  })

  it('a within_file option has no side and keeps the match behaviour', () => {
    expect(optionLabel(
      c({ field: 'account_manager', kind: 'within_file', entity: 'placement' }),
      { value: 'AM1', rows: [0, 4] },
      nameFor,
    )).toBe('Silvia Guidi')
  })

  it('other fields are unaffected by the side options', () => {
    expect(displayValue('placement.start_date', '2026-03-01', nameFor, { side: 'db', entityName: existing }))
      .toBe('2026-03-01')
    expect(displayValue('candidate.name', '{"first_name":"Mario","last_name":"Rossi"}', nameFor, { side: 'db' }))
      .toBe('Mario Rossi')
  })
})

describe('clampPage', () => {
  it('total 0 goes to page 1', () => {
    expect(clampPage(2, 0, 200)).toBe(1)
  })

  it('a page past the last goes to the last page', () => {
    expect(clampPage(3, 250, 200)).toBe(2)
    expect(clampPage(9, 400, 200)).toBe(2)
  })

  it('a page below 1 goes to page 1', () => {
    expect(clampPage(0, 450, 200)).toBe(1)
    expect(clampPage(-2, 450, 200)).toBe(1)
  })

  it('a page in range is unchanged', () => {
    expect(clampPage(2, 450, 200)).toBe(2)
    expect(clampPage(1, 200, 200)).toBe(1)
  })

  it('the exact total still lands on the last page', () => {
    expect(clampPage(4, 600, 200)).toBe(3)
  })
})

describe('sendInChunks', () => {
  async function run<T>(inputs: T[], size?: number, failAt?: number) {
    const chunks: T[][] = []
    const boom = new Error('boom')
    const result = await sendInChunks(inputs, async (chunk) => {
      chunks.push(chunk)
      if (failAt !== undefined && chunks.length === failAt) throw boom
    }, size)
    return { chunks, result, boom }
  }

  it('sends nothing for no items and applies none', async () => {
    const { chunks, result } = await run([])
    expect(chunks).toEqual([])
    expect(result).toEqual({ applied: 0 })
  })

  it('sends one item', async () => {
    const { chunks, result } = await run(['a'])
    expect(chunks).toEqual([['a']])
    expect(result).toEqual({ applied: 1 })
  })

  it('exactly 500 is one chunk', async () => {
    const items = Array.from({ length: 500 }, (_, i) => i)
    const { chunks, result } = await run(items)
    expect(chunks.map(chunk => chunk.length)).toEqual([500])
    expect(result).toEqual({ applied: 500 })
  })

  it('501 is 500 then 1', async () => {
    const items = Array.from({ length: 501 }, (_, i) => i)
    const { chunks, result } = await run(items)
    expect(chunks.map(chunk => chunk.length)).toEqual([500, 1])
    expect(result).toEqual({ applied: 501 })
  })

  it('1200 is 500, 500, 200', async () => {
    const items = Array.from({ length: 1200 }, (_, i) => i)
    const { chunks, result } = await run(items)
    expect(chunks.map(chunk => chunk.length)).toEqual([500, 500, 200])
    expect(result).toEqual({ applied: 1200 })
  })

  it('a failing second chunk applies the first and stops', async () => {
    const items = Array.from({ length: 1200 }, (_, i) => i)
    const { chunks, result, boom } = await run(items, undefined, 2)
    expect(chunks.map(chunk => chunk.length)).toEqual([500, 500])
    expect(result).toEqual({ applied: 500, error: boom })
  })

  it('respects a custom chunk size', async () => {
    const { chunks, result } = await run([1, 2, 3, 4, 5], 2)
    expect(chunks.map(chunk => chunk.length)).toEqual([2, 2, 1])
    expect(result).toEqual({ applied: 5 })
  })
})

describe('commitBlocked', () => {
  const clear = { pending: 0, bulkActive: false, fetching: false, committing: false, hasSummary: true, listError: false }

  it('only an idle screen with a summary may commit', () => {
    expect(commitBlocked(clear)).toBeNull()
  })

  it('a saving decision blocks', () => {
    expect(commitBlocked({ ...clear, pending: 1 })).toBe('Saving decisions…')
  })

  it('a bulk run blocks', () => {
    expect(commitBlocked({ ...clear, bulkActive: true })).toBe('Applying decisions…')
  })

  it('a fetching conflicts list blocks', () => {
    expect(commitBlocked({ ...clear, fetching: true })).toBe('Refreshing conflicts…')
  })

  it('an in-flight commit blocks', () => {
    expect(commitBlocked({ ...clear, committing: true })).toBe('Committing…')
  })

  it('a failed list refresh blocks with a retry message', () => {
    expect(commitBlocked({ ...clear, listError: true })).toBe('The conflicts list could not be refreshed — retry first')
  })

  it('a missing summary blocks', () => {
    expect(commitBlocked({ ...clear, hasSummary: false })).toBe('Waiting for the summary…')
  })

  it('the most specific state wins', () => {
    expect(commitBlocked({ ...clear, pending: 1, bulkActive: true, fetching: true })).toBe('Saving decisions…')
    expect(commitBlocked({ ...clear, pending: 1, bulkActive: true, fetching: true, committing: true })).toBe('Committing…')
    expect(commitBlocked({ ...clear, listError: true, fetching: true })).toBe('Refreshing conflicts…')
    expect(commitBlocked({ ...clear, listError: true, bulkActive: true })).toBe('Applying decisions…')
    expect(commitBlocked({ ...clear, listError: true, committing: true })).toBe('Committing…')
    expect(commitBlocked({ ...clear, listError: true, hasSummary: false })).toBe('The conflicts list could not be refreshed — retry first')
  })
})

describe('commitConfirmation', () => {
  const stale = 'Decisions changed while the dialog was open — review the summary and commit again.'

  it('commits only when confirmed with no blocking reason', () => {
    expect(commitConfirmation(true, null)).toEqual({ commit: true })
  })

  it('a confirmed commit blocked by a busy screen toasts the stale-summary reason', () => {
    expect(commitConfirmation(true, 'Saving decisions…')).toEqual({
      commit: false,
      toast: { title: stale, color: 'warning' },
    })
  })

  it('a cancelled or dismissed dialog does not commit and does not toast', () => {
    expect(commitConfirmation(false, null)).toEqual({ commit: false })
    expect(commitConfirmation(undefined, 'Saving decisions…')).toEqual({ commit: false })
  })
})
