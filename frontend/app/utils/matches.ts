import type { Match, MatchDecisionInput, MatchEntity, MatchSuggestion } from '~/types'
import { isValidEmail } from './email'
import { normalizeDecimalInput } from '~/utils/format'

/**
 * Review 2's pure model helpers: what one decision sends to
 * `PUT /imports/{id}/matches`, the create attribute form's fields and their
 * normalization, the missing-required check, the suggestion labels, the row
 * PATCH body, the pending-first match order and the two review sub-stages.
 *
 * Percent stays a string: `normalizeAttribute` reuses `normalizeDecimalInput`
 * and compares the normalized text for the 0–100 range, so no value is ever
 * turned into a float here.
 */

/** The client-side halves of Review 2 when the server status is `awaiting_matches`. */
export type MatchStage = 'missing' | 'matches'

/**
 * The stage to show: an explicit valid `?stage=` wins; otherwise missing items
 * come first, unless the rows query says no row needs review.
 */
export function normalizeMatchStage(value: unknown, rowsNeedingReview: number | null = null): MatchStage {
  if (value === 'missing' || value === 'matches') return value
  return rowsNeedingReview === 0 ? 'matches' : 'missing'
}

/**
 * One page of matches with the pending ones first, preserving the server's
 * order inside each group. Never mutates the input.
 */
export function pendingFirst(matches: Match[]): Match[] {
  return [
    ...matches.filter(match => match.decision === 'pending'),
    ...matches.filter(match => match.decision !== 'pending'),
  ]
}

/** One decision the user makes on a match (the three API actions). */
export type MatchChoice =
  | { kind: 'link'; matchedId: string }
  | { kind: 'create'; attributes?: Record<string, unknown> }
  | { kind: 'merge'; mergedInto: string }

/**
 * The single `MatchDecisionInput` for a choice. A create never carries
 * `matched_id`; `confirmLeaveCreated` is only set when re-deciding a create
 * whose entity a resumed commit already made (the server asks for it).
 */
export function decisionInput(m: Match, c: MatchChoice, confirmLeaveCreated?: boolean): MatchDecisionInput {
  const base = { match_id: m.id }
  const input: MatchDecisionInput =
    c.kind === 'link'
      ? { ...base, decision: 'link', matched_id: c.matchedId }
      : c.kind === 'create'
        ? {
            ...base,
            decision: 'create',
            ...(c.attributes ? { attributes: c.attributes } : {}),
          }
        : { ...base, decision: 'merge', merged_into: c.mergedInto }
  if (confirmLeaveCreated) input.confirm_leave_created = true
  return input
}

/** The attributes a create cannot omit (the server's own validation wins). */
export function requiredCreateAttributes(entity: MatchEntity): string[] {
  switch (entity) {
    case 'client':
      return ['fee_percentage']
    case 'candidate':
      return ['first_name', 'last_name', 'main_role']
    case 'account_manager':
      return []
  }
}

type AttributeInput = 'text' | 'percent' | 'date' | 'email' | 'tags' | 'switch'

interface AttributeField {
  key: string
  label: string
  input: AttributeInput
  required: boolean
}

/** The create form's fields for an entity, in display order. */
export function createAttributeFields(entity: MatchEntity): {
  key: string
  label: string
  input: AttributeInput
  required: boolean
}[] {
  const fields: AttributeField[] = (() => {
    switch (entity) {
      case 'client':
        return [
          { key: 'name', label: 'Name', input: 'text', required: false },
          { key: 'fee_percentage', label: 'Fee %', input: 'percent', required: true },
          { key: 'courtesy_emails', label: 'Courtesy emails', input: 'tags', required: false },
          { key: 'requires_po', label: 'Requires PO', input: 'switch', required: false },
        ]
      case 'candidate':
        return [
          { key: 'first_name', label: 'First name', input: 'text', required: true },
          { key: 'last_name', label: 'Last name', input: 'text', required: true },
          { key: 'birth_date', label: 'Birth date', input: 'date', required: false },
          { key: 'nationality', label: 'Nationality', input: 'text', required: false },
          { key: 'main_role', label: 'Main role', input: 'text', required: true },
        ]
      case 'account_manager':
        return [
          { key: 'name', label: 'Name', input: 'text', required: false },
          { key: 'email', label: 'Email', input: 'email', required: false },
        ]
    }
  })()
  return fields
}

function isBlank(value: unknown): boolean {
  if (value === undefined || value === null) return true
  if (typeof value === 'string') return value.trim() === ''
  if (Array.isArray(value)) return value.length === 0
  return false
}

/** The required attribute keys that are absent or blank in `attributes`. */
export function missingRequired(entity: MatchEntity, attributes: Record<string, unknown>): string[] {
  return requiredCreateAttributes(entity).filter(key => isBlank(attributes[key]))
}

/**
 * A candidate create decision is flagged when its saved attributes lack any
 * of first_name, last_name or role; other decisions and entities are never
 * flagged. The missing keys keep the required order.
 */
export function missingCandidateAttributes(match: Match): string[] {
  if (match.entity !== 'candidate' || match.decision !== 'create') return []
  return missingRequired('candidate', match.attributes ?? {})
}

const CANDIDATE_ATTRIBUTE_LABELS: Record<string, string> = {
  first_name: 'first name',
  last_name: 'last name',
  main_role: 'main role',
}

/** Human labels for the candidate create badge and alert ("first name", "main role"). */
export function candidateAttributeLabels(keys: string[]): string[] {
  return keys.map(key => CANDIDATE_ATTRIBUTE_LABELS[key] ?? key)
}

const SURNAME_PARTICLES = new Set([
  'di', 'de', 'da', 'del', 'della', 'dei', 'lo', 'la', 'dal', 'van', 'von', 'mc',
])

/**
 * The e2e test's display-name heuristic: split the last whitespace-separated
 * unit as the surname, keeping the particles di/de/da/del/della/dei/lo/la/
 * dal/van/von/mc attached to the following word. A one-word name goes to
 * first_name; an empty display gives two empty strings.
 */
export function splitCandidateName(display: string): { first_name: string; last_name: string } {
  const tokens = display.trim().split(/\s+/).filter(Boolean)
  const units: string[] = []
  for (let i = 0; i < tokens.length; i++) {
    const token = tokens[i]!
    if (SURNAME_PARTICLES.has(token.toLowerCase()) && i + 1 < tokens.length) {
      units.push(`${token} ${tokens[i + 1]!}`)
      i++
    } else {
      units.push(token)
    }
  }
  if (units.length === 0) return { first_name: '', last_name: '' }
  if (units.length === 1) return { first_name: units[0]!, last_name: '' }
  return {
    first_name: units.slice(0, -1).join(' '),
    last_name: units[units.length - 1]!,
  }
}

/**
 * The Create form's starting attributes: the match's own attributes, with
 * missing candidate names suggested from `source_display`. `role` is never
 * prefilled. The result is a fresh object so the match stays untouched.
 */
export function prefilledCreateAttributes(match: Match): Record<string, unknown> {
  const attributes = { ...(match.attributes ?? {}) }
  if (match.entity !== 'candidate') return attributes
  const split = splitCandidateName(match.source_display ?? '')
  if (isBlank(attributes.first_name) && split.first_name) attributes.first_name = split.first_name
  if (isBlank(attributes.last_name) && split.last_name) attributes.last_name = split.last_name
  return attributes
}

/**
 * Normalizes one attribute field's raw input.
 *
 * - percent: `normalizeDecimalInput`, 0–100 inclusive (string comparison);
 * - date: strict `YYYY-MM-DD` and a real calendar day;
 * - email: basic `local@domain.tld` shape;
 * - tags: trimmed non-empty strings, input order and letter case kept;
 * - switch: a boolean (`"true"` / `"false"` accepted);
 * - text: trimmed.
 *
 * An empty optional value is left out (`value: undefined`); an empty
 * required one is an error.
 */
export function normalizeAttribute(
  field: { key: string; label: string; input: AttributeInput; required: boolean },
  raw: unknown,
): { value?: unknown; error?: string } {
  const blank = isBlank(raw)
  if (blank) {
    return field.required ? { error: 'Required' } : { value: undefined }
  }

  switch (field.input) {
    case 'percent': {
      const text = typeof raw === 'string' ? raw : String(raw)
      const normalized = normalizeDecimalInput(text)
      if (normalized === null) return { error: 'Enter a percentage' }
      if (!percentInRange(normalized)) return { error: 'Must be between 0 and 100' }
      return { value: normalized }
    }
    case 'date': {
      const text = typeof raw === 'string' ? raw.trim() : ''
      return isIsoDate(text) ? { value: text } : { error: 'Use YYYY-MM-DD' }
    }
    case 'email': {
      const text = typeof raw === 'string' ? raw.trim() : ''
      return isValidEmail(text) ? { value: text } : { error: 'Enter a valid email' }
    }
    case 'tags': {
      const items = Array.isArray(raw)
        ? raw.map(item => String(item))
        : String(raw).split(/[,;\n]/)
      const tags = items.map(item => item.trim()).filter(item => item !== '')
      return tags.length ? { value: tags } : { value: undefined }
    }
    case 'switch': {
      if (typeof raw === 'boolean') return { value: raw }
      const text = String(raw).trim().toLowerCase()
      if (text === 'true') return { value: true }
      if (text === 'false') return { value: false }
      return { value: Boolean(raw) }
    }
    case 'text': {
      const text = String(raw).trim()
      return text === ''
        ? field.required ? { error: 'Required' } : { value: undefined }
        : { value: text }
    }
  }
}

/** `"15.50"` → true; a normalized decimal string is compared as text. */
function percentInRange(normalized: string): boolean {
  if (normalized.startsWith('-')) return false
  const [int = '', dec = ''] = normalized.split('.')
  if (int.length < 3) return true
  if (int.length > 3) return false
  if (int < '100') return true
  return int === '100' && dec === '00'
}

function isIsoDate(text: string): boolean {
  if (!/^(\d{4})-(\d{2})-(\d{2})$/.test(text)) return false
  const date = new Date(`${text}T00:00:00Z`)
  return !Number.isNaN(date.getTime()) && date.toISOString().slice(0, 10) === text
}

/**
 * A suggestion's radio label: its name, the integer percent
 * (`Math.floor(score * 100)`) and whether it is an existing entity or
 * another match of this file. In-file names come from the match lookup, so
 * a suggestion without a server name still gets the match's display name.
 */
export function suggestionLabel(s: MatchSuggestion, matchName: (id: string) => string | undefined): string {
  const name = s.id === null && s.in_file_match_id
    ? matchName(s.in_file_match_id) ?? s.name
    : s.name
  const where = s.id === null ? 'in this file' : 'existing'
  return `${name} · ${Math.floor(s.score * 100)}% · ${where}`
}

/**
 * The PATCH body for one row: blank keys are dropped (an untouched issue
 * input is not a value), and `skip` is only present when it is asked for.
 */
export function rowPatch(values: Record<string, string>, skip = false): {
  values?: Record<string, string>
  skip?: boolean
} {
  const patch: { values?: Record<string, string>; skip?: boolean } = {}
  const kept: Record<string, string> = {}
  for (const [key, value] of Object.entries(values)) {
    if (typeof value === 'string' && value.trim() !== '') kept[key] = value
  }
  if (Object.keys(kept).length) patch.values = kept
  if (skip) patch.skip = true
  return patch
}

/**
 * Per-match in-flight bookkeeping. `start` refuses a second decision on a
 * match that is already saving (returns false), so a double click cannot send
 * two PUTs; `finish` only clears its own id. No Vue here: Review 2 keeps a
 * separate reactive map for rendering, and this is the testable gate.
 */
export interface PendingTracker {
  start(id: string): boolean
  finish(id: string): void
  isPending(id: string): boolean
}

export function createPendingTracker(): PendingTracker {
  const pending = new Set<string>()
  return {
    start(id) {
      if (pending.has(id)) return false
      pending.add(id)
      return true
    },
    finish(id) {
      pending.delete(id)
    },
    isPending(id) {
      return pending.has(id)
    },
  }
}

/**
 * Reconciles an open row form with the server's current issue fields.
 *
 * Only keys the user has edited (`dirty`) keep their local value; every
 * untouched key takes the server's new `raw`, a removed key disappears and a
 * new key is prefilled. With the same fields and raws the result equals
 * `prev`, so a background refetch never wipes typing.
 */
export function mergeRowFormValues(
  prev: Record<string, string>,
  dirty: ReadonlySet<string>,
  nextFields: { key: string; raw: string }[],
): Record<string, string> {
  const next: Record<string, string> = {}
  for (const field of nextFields) {
    next[field.key] = dirty.has(field.key) && Object.prototype.hasOwnProperty.call(prev, field.key)
      ? prev[field.key]!
      : field.raw
  }
  return next
}

/** What a decided match points at, for the card's badge line. */
export interface DecisionTargetContext {
  matchName(id: string): string | undefined
  suggestions: MatchSuggestion[]
  entityName(id: string): string | undefined
}

/**
 * The label next to a decided match's badge: a link prefers the suggestion it
 * came from, then the fetched entity name, then the raw id; a merge uses the
 * other match's display name, then its id. Pending and create have no target.
 */
export function decisionTargetLabel(m: Match, ctx: DecisionTargetContext): string | undefined {
  if (m.decision === 'link' && m.matched_id) {
    return ctx.suggestions.find(suggestion => suggestion.id === m.matched_id)?.name
      ?? ctx.entityName(m.matched_id)
      ?? m.matched_id
  }
  if (m.decision === 'merge' && m.merged_into) {
    return ctx.matchName(m.merged_into) ?? m.merged_into
  }
  return undefined
}
