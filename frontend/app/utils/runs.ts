import type { EntryKey } from '@pinia/colada'
import type { BillingRun } from '~/types'
import { formatDateTime } from './format'
import { qk } from './queryKeys'

/**
 * The billing-run helpers behind "Calculate now" (design, "Invoices →
 * Calculation"). Pure decisions only — the button owns the timers, the
 * query cache and the toasts, so this file stays trivially testable.
 */

/** The `GET /billing-runs?limit=1` query the button reads and writes. */
export function latestRunKey(): EntryKey {
  return [...qk.runs.all, 'latest']
}

/** How long the safety poll may run before it gives up (the event normally ends it). */
export const RUN_POLL_INTERVAL_MS = 1500
export const RUN_POLL_MAX_MS = 120_000

/** Queued or running: the run is still going and the button stays loading. */
export function isRunActive(run: BillingRun | null | undefined): boolean {
  return run?.status === 'queued' || run?.status === 'running'
}

/** Whether the safety poll should ask again: still active and inside its deadline. */
export function shouldPoll(
  run: BillingRun | null | undefined,
  startedAtMs: number,
  nowMs: number,
  maxMs: number,
): boolean {
  return isRunActive(run) && nowMs - startedAtMs < maxMs
}

/** The trigger as the UI writes it. */
const TRIGGER_LABEL: Record<BillingRun['trigger'], string> = {
  manual: 'manual',
  import_commit: 'import commit',
  schedule: 'daily schedule',
}

/**
 * One line for the invoices navbar: `Last run: import commit · completed ·
 * 14/12/2026 10:42`. The timestamp is the run's own (finished, else started,
 * else created) — never computed from today's date.
 */
export function runSummary(run: BillingRun | null | undefined): string {
  if (!run) return 'No calculation yet'
  const trigger = TRIGGER_LABEL[run.trigger] ?? run.trigger
  const at = formatDateTime(run.finished_at ?? run.started_at ?? run.created_at)
  return `Last run: ${trigger} · ${run.status} · ${at}`
}
