import { describe, expect, it } from 'vitest'
import type { Row } from '../../app/types'
import { findRow } from '../../app/utils/conflicts'

/**
 * `findRow` binary-searches the ordered rows (`sheet_index`, then
 * `row_number`) one `GET /rows?limit=1&offset=` at a time: a page of 1000
 * costs at most ~11 requests, a missing row settles to `null` and the empty
 * list makes exactly one request.
 */

function rowAt(offset: number, rows: { sheet_index: number; row_number: number }[]): Row | undefined {
  const r = rows[offset]
  return r ? ({ ...r } as Row) : undefined
}

describe('findRow', () => {
  it('findRow binary search', async () => {
    const rows = [...Array(1000)].map((_, i) => ({ sheet_index: i < 600 ? 0 : 1, row_number: (i % 600) + 2 }))
    let calls = 0
    const r = await findRow(async (off) => {
      calls++
      return { items: [rowAt(off, rows)].filter(Boolean) as Row[], total: 1000 }
    }, 1, 50)
    expect(r).toMatchObject({ sheet_index: 1, row_number: 50 })
    expect(calls).toBeLessThanOrEqual(12)
  })

  it('findRow missing → null', async () => {
    const rows = [{ sheet_index: 0, row_number: 2 }, { sheet_index: 0, row_number: 4 }]
    expect(await findRow(async off => ({ items: [rowAt(off, rows)].filter(Boolean) as Row[], total: 2 }), 0, 3)).toBeNull()
  })

  it('empty list is one call and null', async () => {
    let calls = 0
    expect(await findRow(async () => {
      calls++
      return { items: [], total: 0 }
    }, 0, 2)).toBeNull()
    expect(calls).toBe(1)
  })

  it('a row before the first and after the last is null', async () => {
    const rows = [...Array(20)].map((_, i) => ({ sheet_index: 0, row_number: i + 2 }))
    expect(await findRow(async off => ({ items: [rowAt(off, rows)].filter(Boolean) as Row[], total: rows.length }), 0, 1)).toBeNull()
    expect(await findRow(async off => ({ items: [rowAt(off, rows)].filter(Boolean) as Row[], total: rows.length }), 0, 99)).toBeNull()
  })

  it('finds the exact boundary rows', async () => {
    const rows = [...Array(30)].map((_, i) => ({ sheet_index: i < 10 ? 0 : 1, row_number: (i % 10) + 2 }))
    const get = async (off: number) => ({ items: [rowAt(off, rows)].filter(Boolean) as Row[], total: rows.length })
    expect(await findRow(get, 0, 2)).toMatchObject({ sheet_index: 0, row_number: 2 })
    expect(await findRow(get, 1, 11)).toMatchObject({ sheet_index: 1, row_number: 11 })
  })

  it('binary search of every row stays within log2(n)+2 calls', async () => {
    const size = 512
    const rows = [...Array(size)].map((_, i) => ({ sheet_index: 0, row_number: i + 2 }))
    const get = async (off: number) => ({ items: [rowAt(off, rows)].filter(Boolean) as Row[], total: rows.length })
    const limit = Math.ceil(Math.log2(size)) + 2
    for (const rowNumber of [2, 3, 129, 256, size + 1]) {
      let calls = 0
      await findRow(async (off) => {
        calls++
        return get(off)
      }, 0, rowNumber)
      expect(calls).toBeLessThanOrEqual(limit)
    }
  })
})
