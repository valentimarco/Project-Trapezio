import type { ImportJob, ImportListItem, ImportList } from '~/types'

/**
 * The pure half of the events plugin's `patchImport` action (Task 8): one
 * `progress` frame turned into the exact cache writes it justifies.
 *
 * A `setQueriesData` pass over the `['imports']` prefix is not usable
 * here: it calls `setEntryState(entry, { error: null, status: 'success',
 * data: updater(...) })` on **every** matching entry, so a single
 * progress frame would wipe failed queries' error state, turn loading
 * queries into empty successes and mark invalidated pages fresh. Instead
 * the plugin inspects the cached entries first and calls `setQueryData`
 * only for the entries this function returns.
 */

/** The counters a `progress` frame carries (chunk phase or commit phase). */
export type ImportCounters = Record<string, number>

/** What the plugin reads off one cached query entry: its key, status and data. */
export interface CachedImportEntry {
  key: readonly unknown[]
  status: string
  data: unknown
}

/** One write the plugin should perform: this key gets this new data. */
export interface ImportPatch {
  key: readonly unknown[]
  data: ImportJob | ImportList
}

/** The `ImportListItem` fields a progress frame can move onto a row. */
function listItemPatch(counters: ImportCounters): Partial<ImportListItem> {
  const patch: Partial<ImportListItem> = {}
  if ('processed_rows' in counters) patch.processed_rows = counters.processed_rows
  if ('committed_records' in counters) patch.committed_records = counters.committed_records
  if ('total_records' in counters) patch.total_records = counters.total_records
  return patch
}

/**
 * A list page's new data — or undefined when the import is not on this
 * page, or nothing would change. The untouched items keep their object
 * references; only the matching item is replaced.
 */
function patchListData(data: unknown, id: string, counters: ImportCounters): ImportList | undefined {
  if (typeof data !== 'object' || data === null || !Array.isArray((data as ImportList).items)) return undefined
  const items = (data as ImportList).items
  const index = items.findIndex(it => typeof it === 'object' && it !== null && it.id === id)
  if (index === -1) return undefined
  const patch = listItemPatch(counters)
  if (Object.keys(patch).length === 0) return undefined
  const current = items[index] as ImportListItem
  const changed = (Object.keys(patch) as (keyof ImportListItem)[]).some(field => current[field] !== patch[field])
  if (!changed) return undefined
  const next = items.slice()
  next[index] = { ...current, ...patch }
  return { ...(data as ImportList), items: next }
}

/** The detail's new data — or undefined when the entry is not that import, or nothing would change. */
function patchDetailData(data: unknown, id: string, counters: ImportCounters): ImportJob | undefined {
  if (typeof data !== 'object' || data === null || (data as ImportJob).id !== id) return undefined
  let changed = false
  for (const [field, value] of Object.entries(counters)) {
    if ((data as unknown as Record<string, unknown>)[field] !== value) {
      changed = true
      break
    }
  }
  if (!changed) return undefined
  return { ...(data as ImportJob), ...counters }
}

/**
 * The writes one progress event produces, and only those:
 *
 * - a list page (`['imports', 'list', …]`) whose `items` actually contain
 *   the import gets the row counters;
 * - the detail (`['imports', id]`) gets every counter, as in Task 4;
 * - entries without data, or in error/pending state, are never touched —
 *   their query state must survive the frame;
 * - rows, matches, conflicts, plan and the needs-count never match a key
 *   shape and are never written;
 * - an entry whose data would not change is not written at all, so its
 *   freshness timestamp and state stay as they are.
 */
export function planImportPatches(entries: CachedImportEntry[], id: string, counters: ImportCounters): ImportPatch[] {
  const patches: ImportPatch[] = []
  for (const entry of entries) {
    if (entry.status !== 'success' || entry.data == null) continue
    if (entry.key.length === 2 && entry.key[1] === id) {
      const data = patchDetailData(entry.data, id, counters)
      if (data) patches.push({ key: entry.key, data })
    } else if (entry.key[1] === 'list') {
      const data = patchListData(entry.data, id, counters)
      if (data) patches.push({ key: entry.key, data })
    }
  }
  return patches
}
