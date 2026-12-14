import type { MockDb } from './db'

/**
 * Storage adapter for the mock db: one JSON blob under a versioned
 * localStorage key. `db.ts` owns the shape and decides what a missing,
 * corrupt or version-mismatched blob is worth (the default seed); this
 * file only reads and writes it.
 */
export const DB_STORAGE_KEY = 'gyver.mock.db.v1'
export const DB_VERSION = 1

/** The persisted wrapper, or null when absent, unparsable or malformed. */
export function readPersisted(): { v: number; db: unknown } | null {
  try {
    const raw = localStorage.getItem(DB_STORAGE_KEY)
    if (!raw) return null
    const parsed = JSON.parse(raw) as { v?: unknown; db?: unknown }
    if (typeof parsed?.v !== 'number') return null
    return { v: parsed.v, db: parsed.db }
  } catch {
    return null // blocked storage or corrupt JSON: behave like an empty one
  }
}

export function writePersisted(db: MockDb): void {
  try {
    localStorage.setItem(DB_STORAGE_KEY, JSON.stringify({ v: DB_VERSION, db }))
  } catch {
    // Quota or SecurityError: the db keeps living in memory for this session.
  }
}
