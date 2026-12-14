import { describe, expect, it } from 'vitest'
import { clampPage, lastPage } from '../../app/utils/pagination'

/**
 * The shared page arithmetic. `lastPage` is the pagination visibility rule:
 * a list shows more than one page exactly when `total > pageSize`.
 */
describe('lastPage', () => {
  it('is 1 for an empty list and 2 as soon as total exceeds the page size', () => {
    expect(lastPage(0, 50)).toBe(1)
    expect(lastPage(50, 50)).toBe(1)
    expect(lastPage(51, 50)).toBe(2)
    expect(lastPage(120, 50)).toBe(3)
  })
})

describe('clampPage', () => {
  it('keeps a valid page and clamps past the end or below the range', () => {
    expect(clampPage(2, 500, 50)).toBe(2)
    expect(clampPage(4, 60, 50)).toBe(2)
    expect(clampPage(99, 120, 50)).toBe(3)
    expect(clampPage(3, 0, 50)).toBe(1)
    expect(clampPage(0, 500, 50)).toBe(1)
  })
})
