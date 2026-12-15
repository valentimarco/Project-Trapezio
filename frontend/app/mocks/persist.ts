import type { MockDb } from './db'

/**
 * Storage adapter for the mock db: one JSON blob under a localStorage
 * key. `db.ts` owns the shape and decides what a missing, corrupt or
 * version-mismatched blob is worth (the default seed); this file only
 * reads and writes it. The version lives in the payload's `v` field —
 * the key's "v1" is a legacy name kept stable so nothing that knows the
 * key (the reset action, tests) breaks; `v: 2` is the seed with the
 * Task 7 scenarios, so a Task 6 blob (`v: 1`, empty scenarios) is
 * rejected and re-seeded instead of loading as a blank billing world.
 */
export const DB_STORAGE_KEY = 'gyver.mock.db.v1'
export const DB_VERSION = 2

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
