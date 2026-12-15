import { describe, expect, it } from 'vitest'
import type { ImportListItem } from '../../app/types'
import { importFilterQuery, importProgress } from '../../app/utils/importFilters'

/** A minimal list item; every test overrides what matters to it. */
function item(over: Partial<ImportListItem>): ImportListItem {
  return {
    id: 'i1',
    status: 'processing',
    file_name: 'f.xlsx',
    file_ext: 'xlsx',
    file_size: 10,
    error: null,
    total_rows: 0,
    processed_rows: 0,
    committed_records: 0,
    total_records: null,
    created_at: '2026-12-13T09:00:00Z',
    updated_at: '2026-12-13T09:10:00Z',
    ...over,
  }
}

describe('importFilters', () => {
  it('filters', () => {
    expect(importFilterQuery('needs')).toEqual({ needs_action: true }); expect(importFilterQuery('failed')).toEqual({ status: 'failed' }); expect(importFilterQuery('all')).toEqual({})
  })

  it('every tab maps to its query', () => {
    expect(importFilterQuery('all')).toEqual({})
    expect(importFilterQuery('needs')).toEqual({ needs_action: true })
    expect(importFilterQuery('completed')).toEqual({ status: 'completed' })
    expect(importFilterQuery('failed')).toEqual({ status: 'failed' })
    expect(importFilterQuery('cancelled')).toEqual({ status: 'cancelled' })
  })

  it('progress is a dash until counters exist', () => {
    expect(importProgress(item({ status: 'uploaded' }))).toEqual({ label: '—' })
    expect(importProgress(item({ status: 'awaiting_review' }))).toEqual({ label: '—' })
    expect(importProgress(item({ status: 'failed' }))).toEqual({ label: '—' })
    expect(importProgress(item({ status: 'cancelled' }))).toEqual({ label: '—' })
    expect(importProgress(item({ status: 'processing', total_rows: 0 }))).toEqual({ label: '—' })
    // total_records alone does not turn the records pair on before the commit.
    expect(importProgress(item({ status: 'awaiting_commit', total_records: 300 }))).toEqual({ label: '—' })
  })

  it('progress counts rows before the commit', () => {
    expect(importProgress(item({ status: 'processing', processed_rows: 23, total_rows: 40 })))
      .toEqual({ label: '23/40', value: 57 })
    expect(importProgress(item({ status: 'awaiting_commit', processed_rows: 40, total_rows: 40 })))
      .toEqual({ label: '40/40', value: 100 })
  })

  it('progress counts records while committing and after completion', () => {
    expect(importProgress(item({ status: 'committing', committed_records: 100, total_records: 412, processed_rows: 40, total_rows: 40 })))
      .toEqual({ label: '100/412', value: 24 })
    expect(importProgress(item({ status: 'completed', committed_records: 412, total_records: 412 })))
      .toEqual({ label: '412/412', value: 100 })
  })

  it('a failed import shows the pair that exists', () => {
    // Failed before the commit: rows.
    expect(importProgress(item({ status: 'failed', processed_rows: 12, total_rows: 40 })))
      .toEqual({ label: '12/40', value: 30 })
    // Failed during the commit: records (total_records is known).
    expect(importProgress(item({ status: 'failed', processed_rows: 40, total_rows: 40, committed_records: 100, total_records: 300 })))
      .toEqual({ label: '100/300', value: 33 })
  })

  it('the percentage floors, never rounds', () => {
    expect(importProgress(item({ processed_rows: 2, total_rows: 3 })).value).toBe(66)
  })
})
