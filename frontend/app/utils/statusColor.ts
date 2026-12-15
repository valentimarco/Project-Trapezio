/**
 * The design's status → `color` map ("Visual design": Nuxt UI badge colors,
 * used on every UBadge, UAlert, UStepper item and toast that shows a status).
 *
 * - done / completed / issued / sent / paid → `success`
 * - waiting for the user (`awaiting_*`) / blocked → `warning`
 * - failed → `error`
 * - running / queued / processing → `info`
 * - cancelled / not sent → `neutral`
 * - `ready_for_review` → `primary`
 *
 * Anything unknown falls back to `neutral` rather than guessing.
 */

export type StatusColor = 'success' | 'warning' | 'error' | 'info' | 'neutral' | 'primary'

export type StatusKind = 'import' | 'invoice' | 'delivery' | 'run'

const IMPORT: Record<string, StatusColor> = {
  // running (the pipeline is working on it)
  uploaded: 'info',
  profiling: 'info',
  splitting: 'info',
  processing: 'info',
  resolving: 'info',
  diffing: 'info',
  commit_queued: 'info',
  committing: 'info',
  // waiting for the user
  awaiting_review: 'warning',
  awaiting_matches: 'warning',
  awaiting_commit: 'warning',
  // done
  completed: 'success',
  // failed
  failed: 'error',
  // cancelled
  cancelled: 'neutral',
}

const INVOICE: Record<string, StatusColor> = {
  blocked: 'warning',
  ready_for_review: 'primary',
  issued: 'success',
  paid: 'success',
}

const DELIVERY: Record<string, StatusColor> = {
  not_sent: 'neutral',
  queued: 'info',
  sent: 'success',
  failed: 'error',
}

const RUN: Record<string, StatusColor> = {
  queued: 'info',
  running: 'info',
  completed: 'success',
  failed: 'error',
}

const BY_KIND: Record<StatusKind, Record<string, StatusColor>> = {
  import: IMPORT,
  invoice: INVOICE,
  delivery: DELIVERY,
  run: RUN,
}

/** Badge color for a status on a given kind of thing; `neutral` when unknown. */
export function statusColor(kind: StatusKind, status: string): StatusColor {
  return BY_KIND[kind][status] ?? 'neutral'
}
