import type { ImportJob, Client } from '~/types'
import type { components } from '~/types/api'

/**
 * The import report's pure helpers (design, "Imports → Done").
 *
 * The report is the backend's: the counts are shown as they arrive, the
 * created entities are linked, and the created clients still missing
 * rules drive the one-time setup prompt. Nothing is derived about billing.
 */

type ImportReport = components['schemas']['ImportReport']

/** A counts card on the report; `tone` is a Nuxt UI color for its highlight. */
export interface ReportTotal {
  label: string
  value: number
  tone: 'success' | 'warning' | 'error' | 'neutral'
}

/**
 * The created clients that still miss rules, in the report's order. Ids
 * that are not in `missing` are ignored, duplicates count once.
 */
export function newClientsNeedingRules(createdIds: string[], missing: Client[]): Client[] {
  const byId = new Map(missing.map(client => [client.id, client]))
  const seen = new Set<string>()
  const out: Client[] = []
  for (const id of createdIds) {
    if (seen.has(id)) continue
    seen.add(id)
    const client = byId.get(id)
    if (client) out.push(client)
  }
  return out
}

/**
 * Whether a client still needs the one-time rules setup. The real backend
 * does not send `rules_configured` yet, so anything but `true` counts as
 * missing.
 */
export function needsRules(client: Client): boolean {
  return client.rules_configured !== true
}

/**
 * The report's counts as cards: committed, blocked, dropped (only when
 * records were dropped), and the rows not ready. Missing keys are skipped,
 * an empty report has no cards.
 */
export function reportTotals(report: ImportReport | null | undefined): ReportTotal[] {
  const counts = report?.counts
  if (!counts) return []

  const out: ReportTotal[] = []
  const add = (label: string, value: number | undefined, tone: ReportTotal['tone']) => {
    if (value !== undefined) out.push({ label, value, tone })
  }

  add('committed', counts.committed_records, 'success')
  add('blocked', counts.blocked_records, 'warning')
  if (counts.dropped_records !== undefined && counts.dropped_records > 0) {
    add('dropped', counts.dropped_records, 'neutral')
  }
  add('needs review', counts.rows_not_ready?.needs_review, 'warning')
  add('error', counts.rows_not_ready?.error, 'error')
  add('skipped', counts.rows_not_ready?.skipped, 'neutral')
  return out
}

/** Where a created entity opens from the report; account managers have no page. */
export function entityLinks(kind: 'clients' | 'candidates' | 'account_managers', id: string): string | undefined {
  switch (kind) {
    case 'clients':
      return `/clients/${id}`
    case 'candidates':
      return `/candidates?edit=${id}`
    case 'account_managers':
      return undefined
  }
}

/** A not-imported reason split at its first `": "`; a reason without a code keeps the whole text. */
export function reasonCode(reason: string): { code: string; text: string } {
  const at = reason.indexOf(': ')
  if (at === -1) return { code: '', text: reason }
  return { code: reason.slice(0, at), text: reason.slice(at + 2) }
}

/** The report of an import, or an empty object (the contract's empty state). */
export function importReport(job: Pick<ImportJob, 'report'>): ImportReport {
  return job.report ?? {}
}

/** Whether the import's report carries anything worth showing. */
export function hasReport(report: ImportReport | null | undefined): boolean {
  return !!report && Object.keys(report).length > 0
}
