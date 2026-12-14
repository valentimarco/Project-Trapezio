import type { ImportStatus } from '~/types'

/**
 * Safety net for the import flow page: while the pipeline itself is working
 * (no human step, not finished) the page re-reads the import every few
 * seconds, so a live event that never arrived cannot leave the stepper on an
 * old step until a reload. The SSE stream stays the fast path; this only
 * guarantees the page converges.
 */

export const IMPORT_POLL_MS = 3000

const WORKING: ReadonlySet<string> = new Set<ImportStatus>([
  'uploaded',
  'profiling',
  'splitting',
  'processing',
  'resolving',
  'diffing',
  'commit_queued',
  'committing',
])

/** True for the statuses the pipeline moves out of by itself. */
export function shouldPollImport(status: string | undefined): boolean {
  return status !== undefined && WORKING.has(status)
}
