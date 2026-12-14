/**
 * The per-match UI draft kept in localStorage: the picked suggestion, link
 * target (id + label), merge target (id + label), and the create form's open
 * state and attribute values. One key per import and match:
 * `gyver.matchDraft.<importId>.<matchId>`.
 *
 * Pure and tolerant: missing/unavailable storage, blocked storage methods,
 * corrupt JSON and foreign/other-version payloads all resolve to null or a
 * no-op, never an exception.
 */

export const MATCH_DRAFT_VERSION = 1 as const

export type MatchDraftValue = string | string[] | boolean

export interface MatchDraftTarget {
  id: string
  label: string
}

export interface MatchDraftCreate {
  open: boolean
  values?: Record<string, MatchDraftValue>
}

/** Which of the card's three panels was open. */
export type MatchDraftMode = 'link' | 'create' | 'merge'

export interface MatchDraft {
  version: typeof MATCH_DRAFT_VERSION
  /** The open panel; absent in drafts saved before panels existed. */
  mode?: MatchDraftMode
  /** The picked suggestion's key, as in `suggestionKey`. */
  suggestion?: string
  link?: MatchDraftTarget
  merge?: MatchDraftTarget
  create?: MatchDraftCreate
}

/** The subset of Storage used here; global `localStorage` satisfies it. */
export interface DraftStorage {
  readonly length: number
  getItem(key: string): string | null
  setItem(key: string, value: string): void
  removeItem(key: string): void
  key(index: number): string | null
}

const PREFIX = 'gyver.matchDraft.'

export function matchDraftKey(importId: string, matchId: string): string {
  return `${PREFIX}${importId}.${matchId}`
}

function importPrefix(importId: string): string {
  return `${PREFIX}${importId}.`
}

/** Global localStorage when present and readable; null in SSR or when blocked. */
function defaultStorage(): DraftStorage | null {
  try {
    return typeof localStorage === 'undefined' ? null : localStorage
  } catch {
    return null
  }
}

function resolveStorage(storage?: DraftStorage): DraftStorage | null {
  return storage ?? defaultStorage()
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function cleanTarget(value: unknown): MatchDraftTarget | undefined {
  if (!isRecord(value)) return undefined
  if (typeof value.id !== 'string' || value.id === '') return undefined
  if (typeof value.label !== 'string') return undefined
  return { id: value.id, label: value.label }
}

function cleanValues(value: unknown): Record<string, MatchDraftValue> | undefined {
  if (!isRecord(value)) return undefined
  const clean: Record<string, MatchDraftValue> = {}
  for (const [key, item] of Object.entries(value)) {
    if (typeof item === 'string' || typeof item === 'boolean') {
      clean[key] = item
    } else if (Array.isArray(item) && item.every(entry => typeof entry === 'string')) {
      clean[key] = [...item]
    }
  }
  return clean
}

function cleanCreate(value: unknown): MatchDraftCreate | undefined {
  if (!isRecord(value) || typeof value.open !== 'boolean') return undefined
  const create: MatchDraftCreate = { open: value.open }
  if (value.values !== undefined) {
    const values = cleanValues(value.values)
    if (values && Object.keys(values).length) create.values = values
  }
  return create
}

/** Parses a stored draft; null for anything that is not a v1 draft object. */
export function parseMatchDraft(raw: string | null): MatchDraft | null {
  if (raw === null) return null
  let parsed: unknown
  try {
    parsed = JSON.parse(raw)
  } catch {
    return null
  }
  if (!isRecord(parsed) || parsed.version !== MATCH_DRAFT_VERSION) return null

  const draft: MatchDraft = { version: MATCH_DRAFT_VERSION }
  if (parsed.mode === 'link' || parsed.mode === 'create' || parsed.mode === 'merge') {
    draft.mode = parsed.mode
  }
  if (typeof parsed.suggestion === 'string' && parsed.suggestion !== '') {
    draft.suggestion = parsed.suggestion
  }
  const link = cleanTarget(parsed.link)
  if (link) draft.link = link
  const merge = cleanTarget(parsed.merge)
  if (merge) draft.merge = merge
  const create = cleanCreate(parsed.create)
  if (create) draft.create = create
  return draft
}

function serializeMatchDraft(draft: MatchDraft): string {
  const out: Record<string, unknown> = { version: MATCH_DRAFT_VERSION }
  if (draft.mode) out.mode = draft.mode
  if (draft.suggestion) out.suggestion = draft.suggestion
  if (draft.link) out.link = { id: draft.link.id, label: draft.link.label }
  if (draft.merge) out.merge = { id: draft.merge.id, label: draft.merge.label }
  if (draft.create) {
    const create: Record<string, unknown> = { open: draft.create.open }
    if (draft.create.values && Object.keys(draft.create.values).length) {
      create.values = { ...draft.create.values }
    }
    out.create = create
  }
  return JSON.stringify(out)
}

export function readMatchDraft(importId: string, matchId: string, storage?: DraftStorage): MatchDraft | null {
  const store = resolveStorage(storage)
  if (!store) return null
  try {
    return parseMatchDraft(store.getItem(matchDraftKey(importId, matchId)))
  } catch {
    return null
  }
}

export function writeMatchDraft(importId: string, matchId: string, draft: MatchDraft, storage?: DraftStorage): void {
  const store = resolveStorage(storage)
  if (!store) return
  try {
    store.setItem(matchDraftKey(importId, matchId), serializeMatchDraft(draft))
  } catch {
    // QuotaExceededError and friends: the draft stays in memory only.
  }
}

export function clearMatchDraft(importId: string, matchId: string, storage?: DraftStorage): void {
  const store = resolveStorage(storage)
  if (!store) return
  try {
    store.removeItem(matchDraftKey(importId, matchId))
  } catch {
    // Storage blocked or unavailable: nothing to clear.
  }
}

/** Removes every draft of one import (when its matches review is over). */
export function clearImportMatchDrafts(importId: string, storage?: DraftStorage): void {
  const store = resolveStorage(storage)
  if (!store) return
  try {
    const prefix = importPrefix(importId)
    const keys: string[] = []
    for (let index = 0; index < store.length; index++) {
      const key = store.key(index)
      if (key && key.startsWith(prefix)) keys.push(key)
    }
    for (const key of keys) store.removeItem(key)
  } catch {
    // Storage blocked or unavailable: nothing to clear.
  }
}
