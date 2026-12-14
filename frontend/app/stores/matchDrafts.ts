import { defineStore } from 'pinia'
import { ref } from 'vue'
import {
  clearImportMatchDrafts,
  clearMatchDraft,
  readMatchDraft,
  writeMatchDraft,
  type MatchDraft,
} from '~/utils/matchDraft'

/**
 * The matches review's picks, as store state: every match card reads and
 * writes its draft here, and each `set` is written through to localStorage
 * (`gyver.matchDraft.<importId>.<matchId>`) in the same call, so a pick is
 * saved the moment it is made, not when a button is pressed. A reload starts
 * from storage again (`hydrate`); a saved decision or a started diff clears.
 */
export const useMatchDraftsStore = defineStore('matchDrafts', () => {
  const drafts = ref<Record<string, MatchDraft | null>>({})

  function slot(importId: string, matchId: string): string {
    return `${importId}.${matchId}`
  }

  /** Load the stored draft once; later calls keep the in-memory copy. */
  function hydrate(importId: string, matchId: string): MatchDraft | null {
    const key = slot(importId, matchId)
    if (!(key in drafts.value)) drafts.value[key] = readMatchDraft(importId, matchId)
    return drafts.value[key] ?? null
  }

  function get(importId: string, matchId: string): MatchDraft | null {
    return drafts.value[slot(importId, matchId)] ?? null
  }

  /** Keep the draft in the store and (unless `persist` is false) in storage. */
  function set(importId: string, matchId: string, draft: MatchDraft, persist = true): void {
    drafts.value[slot(importId, matchId)] = draft
    if (persist) writeMatchDraft(importId, matchId, draft)
  }

  /** Write the in-memory draft to storage (the delayed half of a typing save). */
  function persist(importId: string, matchId: string): void {
    const draft = get(importId, matchId)
    if (draft) writeMatchDraft(importId, matchId, draft)
  }

  function clear(importId: string, matchId: string): void {
    drafts.value[slot(importId, matchId)] = null
    clearMatchDraft(importId, matchId)
  }

  function clearImport(importId: string): void {
    const prefix = `${importId}.`
    for (const key of Object.keys(drafts.value)) {
      if (key.startsWith(prefix)) drafts.value[key] = null
    }
    clearImportMatchDrafts(importId)
  }

  return { drafts, hydrate, get, set, persist, clear, clearImport }
})
