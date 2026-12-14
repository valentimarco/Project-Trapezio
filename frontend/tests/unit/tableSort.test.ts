import { describe, expect, it } from 'vitest'
import { compareValues, sortRows } from '../../app/utils/tableSort'

interface Row {
  id: string
  name: string | null
  size?: number
  updated: string | null
}

describe('tableSort', () => {
  it('compares strings case-insensitively', () => {
    expect(compareValues('apple', 'Banana')).toBeLessThan(0)
    expect(compareValues('Beta', 'alpha')).toBeGreaterThan(0)
    expect(compareValues('same', 'SAME')).toBe(0)
    expect(compareValues('Beta', 'alpha', true)).toBeLessThan(0)
  })

  it('compares numbers numerically, not lexicographically', () => {
    expect(compareValues(9, 10)).toBeLessThan(0)
    expect(compareValues(10, 9)).toBeGreaterThan(0)
    expect(compareValues(9, 10, true)).toBeGreaterThan(0)
    expect(compareValues(5, 5)).toBe(0)
  })

  it('compares ISO date strings chronologically', () => {
    expect(compareValues('2026-01-02T10:00:00Z', '2026-01-02T09:00:00Z')).toBeGreaterThan(0)
    expect(compareValues('2026-01-02T10:00:00Z', '2026-01-02T11:00:00+02:00')).toBeGreaterThan(0)
    expect(compareValues('2025-12-31', '2026-01-01')).toBeLessThan(0)
    expect(compareValues('2026-01-02T10:00:00Z', '2026-01-02T09:00:00Z', true)).toBeLessThan(0)
  })

  it('keeps null and undefined last in both directions', () => {
    expect(compareValues(null, 'a')).toBeGreaterThan(0)
    expect(compareValues('a', null)).toBeLessThan(0)
    expect(compareValues(undefined, 1)).toBeGreaterThan(0)
    expect(compareValues(1, undefined)).toBeLessThan(0)
    expect(compareValues(null, undefined)).toBe(0)
    expect(compareValues(null, 'a', true)).toBeGreaterThan(0)
    expect(compareValues('a', null, true)).toBeLessThan(0)
    expect(compareValues(undefined, 1, true)).toBeGreaterThan(0)
    expect(compareValues(1, undefined, true)).toBeLessThan(0)
  })

  it('sorts rows with nulls last and is stable in both directions', () => {
    const rows: Row[] = [
      { id: 'a', name: 'beta', updated: '2026-01-01T00:00:00Z' },
      { id: 'b', name: null, updated: '2026-01-03T00:00:00Z' },
      { id: 'c', name: 'Alpha', updated: '2026-01-02T00:00:00Z' },
      { id: 'd', name: 'Beta', updated: '2026-01-03T00:00:00Z' },
      { id: 'e', name: undefined as unknown as string | null, updated: null },
    ]
    const byName = (row: Row) => row.name
    expect(sortRows(rows, byName, { id: 'name', desc: false }).map(r => r.id))
      .toEqual(['c', 'a', 'd', 'b', 'e'])
    // Equal keys ("beta" / "Beta") keep their input order, nulls stay last.
    expect(sortRows(rows, byName, { id: 'name', desc: true }).map(r => r.id))
      .toEqual(['a', 'd', 'c', 'b', 'e'])
    // Equal date keys ("b" before "d") keep their input order, null last.
    const byUpdated = (row: Row) => row.updated
    expect(sortRows(rows, byUpdated, { id: 'updated', desc: true }).map(r => r.id))
      .toEqual(['b', 'd', 'c', 'a', 'e'])
    expect(sortRows(rows, byUpdated, { id: 'updated', desc: false }).map(r => r.id))
      .toEqual(['a', 'c', 'b', 'd', 'e'])
  })

  it('sorts numbers and returns a fresh array without mutating input', () => {
    const rows: Row[] = [
      { id: 'a', name: 'x', size: 20 },
      { id: 'b', name: 'y', size: 3 },
      { id: 'c', name: 'z' },
    ]
    const snapshot = rows.map(r => r.id)
    expect(sortRows(rows, row => row.size, { id: 'size', desc: false }).map(r => r.id))
      .toEqual(['b', 'a', 'c'])
    expect(sortRows(rows, row => row.size, { id: 'size', desc: true }).map(r => r.id))
      .toEqual(['a', 'b', 'c'])
    expect(rows.map(r => r.id)).toEqual(snapshot)
    expect(sortRows(rows, row => row.size, null).map(r => r.id)).toEqual(snapshot)
  })
})
