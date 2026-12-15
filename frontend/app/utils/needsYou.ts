import type { Client, ImportListItem, Invoice } from '~/types'
import { formatDate, formatMoney } from './format'
import { needsRules } from './report'

/**
 * Home's "Needs you" list (design, "Home" + "Human in the loop: the model").
 *
 * The page loads the seven backend lists independently and this pure
 * function merges them client-side: no billing value is derived here, only
 * copy, links, colours, ordering and deduplication of the backend's items.
 * The sources are tolerant of old-shape rows: absent fields never throw.
 */

export type NeedsYouKind =
  | 'import_review'
  | 'import_failed'
  | 'client_rules'
  | 'invoice_blocked'
  | 'invoice_ready'
  | 'invoice_send_failed'
  | 'invoice_overdue'

export type NeedsYouItem = {
  kind: NeedsYouKind
  id: string
  title: string
  detail: string
  at: string
  to: string
  action: string
  color: string
}

export interface NeedsYouSources {
  reviews: ImportListItem[]
  failed: ImportListItem[]
  clients: Client[]
  blocked: Invoice[]
  ready: Invoice[]
  sendFailed: Invoice[]
  overdue: Invoice[]
}

/** The seven Home sources, as the overflow summary names them. */
export type SourceKey = 'reviews' | 'failed' | 'clients' | 'blocked' | 'ready' | 'sendFailed' | 'overdue'

export interface SourceOverflowInput {
  key: SourceKey
  label: string
  loaded: number
  total: number | undefined
  to: string
  /** A dashboard count that is the truth for this source (clients without rules), when loaded. */
  knownTotal?: number
}

/**
 * The sources whose backend total exceeds the rows loaded into the 20-per-source
 * preview. Values are used as given (`knownTotal` wins when present); a source
 * without a numeric total or with nothing hidden is omitted. Input order is kept.
 */
export function sourceOverflow(
  sources: SourceOverflowInput[],
): { label: string; hidden: number; to: string }[] {
  const out: { label: string; hidden: number; to: string }[] = []
  for (const source of sources) {
    // The clients list's total is unfiltered (all clients), so only the
    // dashboard's knownTotal can size the "needs rules" overflow; without it
    // the line is hidden rather than subtracting filtered rows from a total.
    if (source.key === 'clients' && typeof source.knownTotal !== 'number') continue
    const total = source.knownTotal ?? source.total
    if (typeof total !== 'number' || !Number.isFinite(total)) continue
    if (total <= source.loaded) continue
    out.push({ label: source.label, hidden: total - source.loaded, to: source.to })
  }
  return out
}

/** A detail longer than 120 characters is shortened with an ellipsis. */
const DETAIL_MAX = 120

function text(value: unknown, fallback = ''): string {
  return typeof value === 'string' ? value : fallback
}

function detailText(value: string): string {
  return value.length > DETAIL_MAX ? `${value.slice(0, DETAIL_MAX)}…` : value
}

function parseAt(value: unknown): number | null {
  if (typeof value !== 'string' || value.trim() === '') return null
  const ms = Date.parse(value)
  return Number.isFinite(ms) ? ms : null
}

function importItem(
  item: ImportListItem,
  id: string,
  kind: 'import_review' | 'import_failed',
  detail: string,
  color: string,
): NeedsYouItem {
  return {
    kind,
    id,
    title: text(item?.file_name),
    detail: detailText(detail),
    at: text(item?.updated_at),
    to: `/imports/${id}`,
    action: 'Open',
    color,
  }
}

function failedImportItem(item: ImportListItem, id: string): NeedsYouItem {
  const error = text(item?.error)
  const detail = error.trim() !== '' ? error : 'Import failed'
  return importItem(item, id, 'import_failed', detail, 'error')
}

function idOf(value: { id?: unknown } | null | undefined): string {
  return text(value?.id)
}

export function buildNeedsYou(s: NeedsYouSources): NeedsYouItem[] {
  type Candidate = { item: NeedsYouItem; rank: number }
  const candidates: Candidate[] = []

  const failedMap = new Map<string, ImportListItem>()
  for (const item of s.failed ?? []) {
    const id = idOf(item)
    if (id === '' || failedMap.has(id)) continue
    failedMap.set(id, item)
  }

  // Imports: `import_failed` wins over `import_review`; each import id once.
  const emittedImports = new Set<string>()
  for (const item of s.reviews ?? []) {
    const id = idOf(item)
    if (id === '' || emittedImports.has(id)) continue
    const error = text(item?.error)
    const hasError = error.trim() !== ''
    if (hasError) {
      // A failed commit (awaiting_commit with error) is an import failure.
      if (failedMap.has(id)) continue
      emittedImports.add(id)
      candidates.push({ item: failedImportItem({ ...item, error }, id), rank: 0 })
      continue
    }
    if (failedMap.has(id)) continue
    emittedImports.add(id)
    const detail =
      item?.status === 'awaiting_matches' ? 'Matches to decide'
        : item?.status === 'awaiting_commit' ? 'Conflicts to decide'
          : 'Plan to review'
    candidates.push({ item: importItem(item, id, 'import_review', detail, 'warning'), rank: 0 })
  }
  for (const item of failedMap.values()) {
    const id = idOf(item)
    if (id === '' || emittedImports.has(id)) continue
    emittedImports.add(id)
    candidates.push({ item: failedImportItem(item, id), rank: 1 })
  }

  // Clients still missing their one-time billing rules.
  const emittedClients = new Set<string>()
  for (const client of s.clients ?? []) {
    const id = idOf(client)
    if (id === '' || emittedClients.has(id)) continue
    if (!needsRules(client)) continue
    emittedClients.add(id)
    candidates.push({
      rank: 2,
      item: {
        kind: 'client_rules',
        id,
        title: text(client?.name),
        detail: 'No billing rules yet',
        at: text(client?.created_at),
        to: `/clients/${id}?tab=rules`,
        action: 'Set rules',
        color: 'info',
      },
    })
  }

  // Invoices dedupe by priority: send_failed > blocked > overdue > ready.
  const sendIds = new Set<string>()
  for (const inv of s.sendFailed ?? []) {
    const id = idOf(inv)
    if (id !== '') sendIds.add(id)
  }
  const blockedIds = new Set<string>()
  for (const inv of s.blocked ?? []) {
    const id = idOf(inv)
    if (id !== '' && !sendIds.has(id)) blockedIds.add(id)
  }
  const overdueIds = new Set<string>()
  for (const inv of s.overdue ?? []) {
    const id = idOf(inv)
    if (id !== '' && !sendIds.has(id) && !blockedIds.has(id)) overdueIds.add(id)
  }
  const readyIds = new Set<string>()
  for (const inv of s.ready ?? []) {
    const id = idOf(inv)
    if (id !== '' && !sendIds.has(id) && !blockedIds.has(id) && !overdueIds.has(id)) readyIds.add(id)
  }

  const emittedInvoices = new Set<string>()
  const invoiceItem = (
    inv: Invoice,
    kind: NeedsYouKind,
    detail: string,
    action: string,
    color: string,
  ): NeedsYouItem => {
    const id = idOf(inv)
    return {
      kind,
      id,
      title: text(inv?.client_name),
      detail: detailText(detail),
      at: text(inv?.updated_at),
      to: `/invoices/${id}`,
      action,
      color,
    }
  }

  for (const inv of s.blocked ?? []) {
    const id = idOf(inv)
    if (id === '' || !blockedIds.has(id) || emittedInvoices.has(id)) continue
    emittedInvoices.add(id)
    const labels = Array.isArray(inv?.missing)
      ? inv.missing
        .map(missing => text(missing?.label))
        .filter(label => label !== '')
      : []
    const detail = labels.length > 0 ? labels.join(', ') : 'Blocked'
    candidates.push({ rank: 3, item: invoiceItem(inv, 'invoice_blocked', detail, 'Fill', 'warning') })
  }

  for (const inv of s.ready ?? []) {
    const id = idOf(inv)
    if (id === '' || !readyIds.has(id) || emittedInvoices.has(id)) continue
    emittedInvoices.add(id)
    candidates.push({
      rank: 4,
      item: invoiceItem(inv, 'invoice_ready', formatMoney(inv?.total), 'Review & send', 'primary'),
    })
  }

  for (const inv of s.sendFailed ?? []) {
    const id = idOf(inv)
    if (id === '' || !sendIds.has(id) || emittedInvoices.has(id)) continue
    emittedInvoices.add(id)
    const error = text((inv as { delivery?: { error?: unknown } } | null | undefined)?.delivery?.error)
    const detail = error.trim() !== '' ? error : 'Sending failed'
    candidates.push({ rank: 5, item: invoiceItem(inv, 'invoice_send_failed', detail, 'Retry', 'error') })
  }

  for (const inv of s.overdue ?? []) {
    const id = idOf(inv)
    if (id === '' || !overdueIds.has(id) || emittedInvoices.has(id)) continue
    emittedInvoices.add(id)
    candidates.push({
      rank: 6,
      item: invoiceItem(inv, 'invoice_overdue', `Due ${formatDate(inv?.due_date)}`, 'Open', 'error'),
    })
  }

  // Oldest first; invalid or missing timestamps go last; ties keep source order.
  return candidates
    .map((candidate, index) => ({ ...candidate, index }))
    .sort((a, b) => {
      const ta = parseAt(a.item.at)
      const tb = parseAt(b.item.at)
      if (ta === null && tb === null) return a.index - b.index
      if (ta === null) return 1
      if (tb === null) return -1
      if (ta !== tb) return ta - tb
      return a.index - b.index
    })
    .map(candidate => candidate.item)
}
