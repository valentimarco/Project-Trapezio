/**
 * Client-side table sorting used by `DataTable`.
 *
 * Pure and dependency-free: the comparator handles the value shapes the
 * lists carry — case-insensitive strings, numbers, ISO date strings and
 * missing values — and `sortRows` is stable. Null/undefined always sort
 * last, in both directions, so an empty cell never jumps to the top when
 * the user flips the sort.
 */

export interface SortSpec {
  id: string
  desc: boolean
}

const ISO_DATE = /^\d{4}-\d{2}-\d{2}(?:[T ]\d{2}:\d{2}(?::\d{2}(?:\.\d+)?)?(?:Z|[+-]\d{2}:?\d{2})?)?$/

function isMissing(value: unknown): value is null | undefined {
  return value === null || value === undefined
}

function isIsoDate(value: unknown): value is string {
  return typeof value === 'string'
    && ISO_DATE.test(value)
    && !Number.isNaN(Date.parse(value))
}

/**
 * Ascending comparator (`desc` flips only the non-missing order):
 * - numbers compare numerically;
 * - two ISO date strings compare as instants (offsets honoured);
 * - everything else compares as lowercase strings;
 * - null/undefined always come last, whichever the direction;
 * - equal values return 0 (stability is `sortRows`' job).
 */
export function compareValues(a: unknown, b: unknown, desc = false): number {
  const aMissing = isMissing(a)
  const bMissing = isMissing(b)
  if (aMissing && bMissing) return 0
  if (aMissing) return 1
  if (bMissing) return -1

  let result: number
  if (typeof a === 'number' && typeof b === 'number') {
    result = a - b
  } else if (isIsoDate(a) && isIsoDate(b)) {
    result = Date.parse(a) - Date.parse(b)
  } else if (typeof a === 'boolean' && typeof b === 'boolean') {
    result = Number(a) - Number(b)
  } else {
    const left = String(a).toLowerCase()
    const right = String(b).toLowerCase()
    result = left < right ? -1 : left > right ? 1 : 0
  }
  return desc ? -result : result
}

/**
 * Sorts a copy of `rows` by one key. Ties keep their input order in both
 * directions (the original index is the tie-breaker), and a null `sort`
 * only copies the rows.
 */
export function sortRows<T>(
  rows: readonly T[],
  getValue: (row: T, index: number) => unknown,
  sort: SortSpec | null | undefined,
): T[] {
  if (!sort) return [...rows]
  return rows
    .map((row, index) => ({ row, index }))
    .sort((a, b) => {
      const compared = compareValues(
        getValue(a.row, a.index),
        getValue(b.row, b.index),
        sort.desc,
      )
      return compared !== 0 ? compared : a.index - b.index
    })
    .map(entry => entry.row)
}
