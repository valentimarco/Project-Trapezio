import type { Row } from '~/types'
import { findRow } from '~/utils/conflicts'

/**
 * The names of one source row for Review 3's fallback label.
 *
 * Rows are ordered by sheet then row number, so one row is a binary search
 * over `GET /imports/{id}/rows?limit=1&offset=k` (`findRow`). Results and
 * in-flight searches are cached per import, keyed `${sheetIndex}:${row}`, so
 * expanding two conflicts of the same record costs one search and two
 * components never repeat it.
 *
 * The cache lives for the session: a skipped row stays missing, and a row
 * the user fixed in Review 2 is reloaded when the import goes back there.
 */

const cache = new Map<string, Map<string, Row | null>>()
const inFlight = new Map<string, Map<string, Promise<Row | null>>>()

function mapFor<T>(maps: Map<string, Map<string, T>>, importId: string): Map<string, T> {
  let found = maps.get(importId)
  if (!found) {
    found = new Map<string, T>()
    maps.set(importId, found)
  }
  return found
}

/** Drops one import's cached rows (going back to Review 2 may fix them). */
export function forgetRowLookup(importId: string): void {
  cache.delete(importId)
  inFlight.delete(importId)
}

export function useRowLookup(importId: string): {
  find(sheetIndex: number, rowNumber: number): Promise<Row | null>
} {  const { api, unwrap } = useApi()

  async function find(sheetIndex: number, rowNumber: number): Promise<Row | null> {
    const key = `${sheetIndex}:${rowNumber}`
    const rows = mapFor(cache, importId)
    if (rows.has(key)) return rows.get(key) ?? null

    const pending = mapFor(inFlight, importId)
    const running = pending.get(key)
    if (running) return running

    const promise = findRow(
      offset => unwrap(api.GET('/imports/{id}/rows', {
        params: { path: { id: importId }, query: { limit: 1, offset } },
      })),
      sheetIndex,
      rowNumber,
    ).then((row) => {
      rows.set(key, row)
      pending.delete(key)
      return row
    }).catch((error) => {
      pending.delete(key)
      throw error
    })

    pending.set(key, promise)
    return promise
  }

  return { find }
}
