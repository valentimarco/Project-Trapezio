import type {
  ConflictDecisionInput,
  ConflictEntity,
  ConflictKind,
  ConflictOption,
  ConflictWithOwner,
  Row,
} from '~/types'

/**
 * Review 3's pure model helpers.
 *
 * A conflict names what it is about in up to four ways: the billing
 * contract's `owner` label, the match of an entity the import creates, the
 * record sequence with its sheet and row, and — only once the user expands
 * it — the names loaded from `GET /rows`.
 *
 * Values are shown, never derived: `candidate.name` is JSON text whose two
 * names render "First Last", `account_manager` values are match ids rendered
 * by the match's display name, everything else is the raw string. A null is
 * `—` (an empty file cell is never a conflict in the first place).
 */

/** The summary every `GET /imports/{id}/conflicts` page carries. */
export interface ConflictSummary {
  to_create: number
  to_update: number
  not_imported: number
  already_invoiced: number
  blocked: { reason: string; count: number }[]
}

/** One field's conflicts, in first-seen order. */
export interface FieldGroup {
  field: string
  entity: ConflictEntity
  items: ConflictWithOwner[]
}

export interface ConflictLabelContext {
  matchName(id: string): string | undefined
  sheetName(index: number): string | undefined
  /** The row loaded by `useRowLookup`, when the user expanded the fallback. */
  row?: Row
}

const DASH = '—'

/** The page size every conflict/row/matches page uses (the API's max). */
export const PAGE_SIZE = 200

function asObject(value: unknown): Record<string, unknown> | null {
  return typeof value === 'object' && value !== null ? value as Record<string, unknown> : null
}

function namePart(value: unknown): string {
  return typeof value === 'string' ? value.trim() : ''
}

/** `{"first_name","last_name"}` → `First Last`, or the raw text when it is not JSON. */
function candidateName(raw: string): string {
  let parsed: unknown
  try {
    parsed = JSON.parse(raw)
  } catch {
    return raw
  }
  const names = asObject(parsed)
  if (!names) return raw
  const full = [namePart(names.first_name), namePart(names.last_name)].filter(Boolean)
  return full.length ? full.join(' ') : raw
}

/** How a value is named on the database or the file side. */
export interface DisplayValueOptions {
  side?: 'db' | 'file'
  /** Names an existing entity id (an account manager's database side). */
  entityName?(id: string): string | undefined
}

/** The value shown for a conflict field; null is a dash. */
export function displayValue(
  field: string,
  v: string | null,
  matchName: (id: string) => string | undefined,
  opts?: DisplayValueOptions,
): string {
  if (v === null) return DASH
  if (field === 'candidate.name') return candidateName(v)
  if (field === 'account_manager') {
    // A db_vs_file database value is the existing account manager's id; its
    // file value and every within_file option are import match ids.
    if (opts?.side === 'db') return opts.entityName?.(v) ?? v
    return matchName(v) ?? v
  }
  return v
}

/** One `ConflictOption`'s label (its value, shown for its field). */
export function optionLabel(
  c: ConflictWithOwner,
  option: ConflictOption,
  matchName: (id: string) => string | undefined,
): string {
  return displayValue(c.field, option.value, matchName)
}

/**
 * The names a loaded row carries: `client.name` and the candidate's full
 * name (or its first and last name fields).
 */
function rowNames(row: Row): string[] {
  const data = asObject(row.data) ?? {}
  const names: string[] = []
  const client = namePart(data['client.name'])
  if (client) names.push(client)

  const full = asObject(data['candidate.full_name'])
  const candidate = full
    ? [namePart(full.first_name), namePart(full.last_name)].filter(Boolean).join(' ')
    : [namePart(data['candidate.first_name']), namePart(data['candidate.last_name'])].filter(Boolean).join(' ')
  if (candidate) names.push(candidate)
  return names
}

/**
 * What a conflict is about: the owner label when the backend sends it,
 * else the match and field, else the record and its first source row.
 * A loaded row appends the client and candidate names.
 */
export function conflictLabel(c: ConflictWithOwner, ctx: ConflictLabelContext): string {
  let label: string
  if (c.owner) {
    label = c.owner.label
  } else if (c.import_match_id) {
    label = `${ctx.matchName(c.import_match_id) ?? `Match ${c.import_match_id}`} · ${c.field}`
  } else if (c.record_seq !== null) {
    const sheet = c.source_rows[0]
    const row = c.source_rows[1]
    const sheetName = sheet !== undefined ? ctx.sheetName(sheet) ?? String(sheet) : ''
    label = `Record #${c.record_seq} · sheet ${sheetName} row ${row ?? ''}`.trimEnd()
  } else {
    label = c.field
  }

  const extra = ctx.row ? rowNames(ctx.row) : []
  return extra.length ? `${label} · ${extra.join(' · ')}` : label
}

/** Groups conflicts by entity + field, in first-seen order. */
export function groupByField(cs: ConflictWithOwner[]): FieldGroup[] {
  const groups = new Map<string, FieldGroup>()
  for (const c of cs) {
    const key = `${c.entity}\u0000${c.field}`
    const found = groups.get(key)
    if (found) found.items.push(c)
    else groups.set(key, { field: c.field, entity: c.entity, items: [c] })
  }
  return [...groups.values()]
}

/** The bulk decisions of a list: `db_vs_file` only; a within-file pick has its own shape. */
export function bulkDecisions(
  cs: ConflictWithOwner[],
  d: 'take_file' | 'keep_db',
): ConflictDecisionInput[] {
  return cs
    .filter(c => c.kind === 'db_vs_file')
    .map(c => ({ conflict_id: c.id, decision: d }))
}

export interface ConflictPage {
  items: ConflictWithOwner[]
  total: number
}

/**
 * Fetches every page of a conflict list. It stops on total, on an empty
 * page and on a page shorter than expected, so a lying `total` or a
 * shrinking list can never loop forever.
 */
export async function fetchAllConflicts(
  get: (offset: number) => Promise<ConflictPage>,
): Promise<ConflictWithOwner[]> {
  const out: ConflictWithOwner[] = []
  let offset = 0
  for (;;) {
    const page = await get(offset)
    out.push(...page.items)

    if (out.length >= page.total || page.items.length === 0) break
    const expected = Math.min(PAGE_SIZE, page.total - offset)
    if (page.items.length < expected) break
    offset += page.items.length
  }
  return out
}

/**
 * Sends decisions in sequential chunks of `size` (the API's bulk limit is
 * 500). It stops at the first failing chunk, never throws and reports how
 * many items the successful chunks carried, so a partial bulk can say what
 * it wrote before the error.
 */
export async function sendInChunks<T>(
  inputs: T[],
  send: (chunk: T[]) => Promise<void>,
  size = 500,
): Promise<{ applied: number; error?: unknown }> {
  const chunkSize = Math.max(1, Math.floor(size))
  let applied = 0
  for (let index = 0; index < inputs.length; index += chunkSize) {
    const chunk = inputs.slice(index, index + chunkSize)
    try {
      await send(chunk)
      applied += chunk.length
    } catch (error) {
      return { applied, error }
    }
  }
  return { applied }
}

export interface CommitGuardState {
  pending: number
  bulkActive: boolean
  fetching: boolean
  committing: boolean
  hasSummary: boolean
  /** The conflicts list refetch failed: the cached summary may be stale. */
  listError: boolean
}

/** Why Commit cannot be pressed now, or null when it can. */
export function commitBlocked(state: CommitGuardState): string | null {
  if (state.committing) return 'Committing…'
  if (state.pending > 0) return 'Saving decisions…'
  if (state.bulkActive) return 'Applying decisions…'
  if (state.fetching) return 'Refreshing conflicts…'
  if (state.listError) return 'The conflicts list could not be refreshed — retry first'
  if (!state.hasSummary) return 'Waiting for the summary…'
  return null
}

export interface CommitConfirmation {
  commit: boolean
  toast?: { title: string; color: 'warning' }
}

/**
 * What to do after the commit dialog closes: commit only when it was
 * confirmed AND the screen stayed idle behind it. A confirmed click that
 * raced a refresh/decision is told why nothing happened.
 */
export function commitConfirmation(confirmed: unknown, reason: string | null): CommitConfirmation {
  if (confirmed !== true) return { commit: false }
  if (reason) {
    return {
      commit: false,
      toast: {
        title: 'Decisions changed while the dialog was open — review the summary and commit again.',
        color: 'warning',
      },
    }
  }
  return { commit: true }
}

/**
 * The flat `[sheet_index, row_number, …]` pairs as objects; an odd trailing
 * value is ignored.
 */
export function parseRowPairs(flat: number[]): { sheetIndex: number; row: number }[] {
  const pairs: { sheetIndex: number; row: number }[] = []
  for (let i = 0; i + 1 < flat.length; i += 2) {
    pairs.push({ sheetIndex: flat[i]!, row: flat[i + 1]! })
  }
  return pairs
}

function compareRow(row: Row, sheetIndex: number, rowNumber: number): number {
  return row.sheet_index - sheetIndex || row.row_number - rowNumber
}

/**
 * Finds one row by binary-searching the ordered rows
 * (`sheet_index`, then `row_number`) one `GET /rows?limit=1&offset=` at a
 * time. A row that was skipped (or is before the first / after the last) is
 * `null`; an empty list costs one request.
 */
export async function findRow(
  get: (offset: number) => Promise<{ items: Row[]; total: number }>,
  sheetIndex: number,
  rowNumber: number,
): Promise<Row | null> {
  let lo = 0
  let hi: number | null = null

  while (hi === null || lo <= hi) {
    const offset: number = hi === null ? lo : Math.floor((lo + hi) / 2)
    const page = await get(offset)
    if (hi === null) hi = page.total - 1

    const row = page.items[0]
    if (!row) return null

    const cmp = compareRow(row, sheetIndex, rowNumber)
    if (cmp === 0) return row
    if (cmp < 0) lo = offset + 1
    else hi = offset - 1
  }
  return null
}
