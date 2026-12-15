import { describe, expect, it } from 'vitest'
import type { ImportJob, ImportListItem, ImportList } from '../../app/types'
import { planImportPatches } from '../../app/utils/importPatch'

/**
 * The pure half of the events plugin's `patchImport` action (Task 8 fix
 * round 1): which cached entries a `progress` frame may touch. A
 * `setQueriesData` pass would mark every entry under the `['imports']`
 * prefix a fresh "success" — wiping error and loading states — so the
 * plugin inspects the entries first and writes only what really changes,
 * via this function.
 */

const ID = '00000000-0000-7000-8000-0000000000a2'

function listItem(over: Partial<ImportListItem> = {}): ImportListItem {
  return {
    id: ID,
    status: 'processing',
    file_name: 'worst.xlsx',
    file_ext: 'xlsx',
    file_size: 100,
    error: null,
    total_rows: 40,
    processed_rows: 23,
    committed_records: 0,
    total_records: null,
    created_at: '2026-12-13T10:42:00Z',
    updated_at: '2026-12-13T10:44:00Z',
    ...over,
  }
}

function detail(over: Partial<ImportJob> = {}): ImportJob {
  return {
    id: ID,
    upload_id: 'U1',
    file_name: 'worst.xlsx',
    file_ext: 'xlsx',
    file_size: 100,
    status: 'processing',
    duplicate_of: null,
    total_rows: 40,
    processed_rows: 23,
    valid_rows: 9,
    needs_review_rows: 0,
    error_rows: 0,
    skipped_rows: 0,
    committed_records: 0,
    total_records: null,
    done_chunks: 3,
    total_chunks: 8,
    error: null,
    report: {},
    started_at: null,
    finished_at: null,
    created_at: '2026-12-13T10:42:00Z',
    updated_at: '2026-12-13T10:44:00Z',
    ...over,
  }
}

/** The list key of one tab/page combination. */
function listKey(): unknown[] {
  return ['imports', 'list', 'all', 1]
}

describe('planImportPatches', () => {
  it('a matching list item gets the counters; the other items keep their reference', () => {
    const other = listItem({ id: 'other', file_name: 'best.xlsx' })
    const match = listItem()
    const data: ImportList = { items: [other, match], total: 2 }
    const [patch] = planImportPatches([{ key: listKey(), status: 'success', data }], ID, { processed_rows: 24, done_chunks: 4 })
    // The matched item gets the counter; `total` and the list shape survive.
    expect(patch.data).toEqual({ items: [other, { ...match, processed_rows: 24 }], total: 2 })
    // An immutable update: the untouched item is the same object.
    expect((patch.data as ImportList).items[0]).toBe(other)
    expect((patch.data as ImportList).items[1]).not.toBe(match)
    // `done_chunks` is not an ImportListItem field: it never lands on the row.
    expect((patch.data as ImportList).items[1]).not.toHaveProperty('done_chunks')
  })

  it('a list that does not carry the import is not written (same reference back)', () => {
    const data: ImportList = { items: [listItem({ id: 'other' })], total: 1 }
    expect(planImportPatches([{ key: listKey(), status: 'success', data }], ID, { processed_rows: 24 })).toEqual([])
  })

  it('the detail entry is patched with every counter, like Task 4 did', () => {
    const data = detail()
    const [patch] = planImportPatches([{ key: ['imports', ID], status: 'success', data }], ID, {
      processed_rows: 25,
      valid_rows: 10,
      done_chunks: 4,
      total_chunks: 8,
    })
    expect(patch.data).toEqual({ ...data, processed_rows: 25, valid_rows: 10, done_chunks: 4 })
  })

  it('an entry whose data would not change is not written', () => {
    const data: ImportList = { items: [listItem({ processed_rows: 24 })], total: 1 }
    expect(planImportPatches([{ key: listKey(), status: 'success', data }], ID, { processed_rows: 24 })).toEqual([])
    expect(planImportPatches([{ key: ['imports', ID], status: 'success', data: detail({ processed_rows: 25 }) }], ID, { processed_rows: 25 })).toEqual([])
  })

  it('entries without data, or in error or pending state, are not touched', () => {
    const data: ImportList = { items: [listItem()], total: 1 }
    expect(planImportPatches([{ key: listKey(), status: 'pending', data: undefined }], ID, { processed_rows: 24 })).toEqual([])
    expect(planImportPatches([{ key: listKey(), status: 'pending', data }], ID, { processed_rows: 24 })).toEqual([])
    expect(planImportPatches([{ key: listKey(), status: 'error', data }], ID, { processed_rows: 24 })).toEqual([])
    expect(planImportPatches([{ key: listKey(), status: 'success', data: null }], ID, { processed_rows: 24 })).toEqual([])
  })

  it('rows, matches, conflicts, plan and the needs-count are never written', () => {
    const rowsLike = { items: [{ id: ID, issues: [] }], total: 1 }
    const counters = { processed_rows: 24 }
    expect(planImportPatches([{ key: ['imports', ID, 'rows'], status: 'success', data: rowsLike }], ID, counters)).toEqual([])
    expect(planImportPatches([{ key: ['imports', ID, 'matches'], status: 'success', data: rowsLike }], ID, counters)).toEqual([])
    expect(planImportPatches([{ key: ['imports', ID, 'conflicts'], status: 'success', data: rowsLike }], ID, counters)).toEqual([])
    expect(planImportPatches([{ key: ['imports', ID, 'plan'], status: 'success', data: { sheets: [], total: 0 } }], ID, counters)).toEqual([])
    expect(planImportPatches([{ key: ['imports', 'needs-count'], status: 'success', data: { items: [], total: 2 } }], ID, counters)).toEqual([])
  })

  it('every paginated/filtered page is inspected independently', () => {
    const page1: ImportList = { items: [listItem()], total: 51 }
    const page2: ImportList = { items: [listItem({ id: 'other' })], total: 51 }
    const patches = planImportPatches([
      { key: ['imports', 'list', 'all', 1], status: 'success', data: page1 },
      { key: ['imports', 'list', 'completed', 1], status: 'success', data: page2 },
      { key: ['imports', 'list', 'needs', 1], status: 'success', data: { items: [], total: 0 } },
    ], ID, { processed_rows: 24 })
    expect(patches).toHaveLength(1)
    expect(patches[0]?.key).toEqual(['imports', 'list', 'all', 1])
  })
})
