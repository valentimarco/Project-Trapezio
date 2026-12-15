import type { ImportListItem, ImportStatus } from '~/types'

/**
 * The Imports list's tab filters (design, "Page layouts → Imports list"):
 * `all` and `needs` are cross-status views the API serves with its own
 * parameters, the other three are the single-status filters `GET /imports`
 * accepts. "Running" is deliberately not a tab — the real endpoint takes
 * one `status` at a time, and running imports show in All with live
 * progress.
 */
export type ImportTab = 'all' | 'needs' | 'completed' | 'failed' | 'cancelled'

/** The `GET /imports` query parameters one tab maps to. */
export function importFilterQuery(tab: ImportTab): { needs_action?: true; status?: ImportStatus } {
  switch (tab) {
    case 'needs': return { needs_action: true }
    case 'completed': return { status: 'completed' }
    case 'failed': return { status: 'failed' }
    case 'cancelled': return { status: 'cancelled' }
    default: return {}
  }
}

/**
 * Statuses past the diff: the progress column counts records
 * (`committed_records`/`total_records`) from here on, rows before. A
 * `failed`/`cancelled` import with `total_records` set got that far, so it
 * shows the record pair too.
 */
const RECORDS_STATUSES: ReadonlySet<string> = new Set(['commit_queued', 'committing', 'completed', 'failed', 'cancelled'])

/**
 * What the progress column shows for one row: a `done/total` label plus the
 * integer percentage the `UProgress` bar takes (`Math.floor` — these are row
 * and record counts, not money), or a dash when the meaningful total is not
 * known yet (null or 0). Never floats beyond that one integer division.
 */
export function importProgress(item: ImportListItem): { label: string; value?: number } {
  const records = RECORDS_STATUSES.has(item.status) && (item.total_records ?? 0) > 0
  const done = records ? item.committed_records : item.processed_rows
  const total = records ? (item.total_records ?? 0) : item.total_rows
  if (!total) return { label: '—' }
  return { label: `${done}/${total}`, value: Math.floor((done * 100) / total) }
}
