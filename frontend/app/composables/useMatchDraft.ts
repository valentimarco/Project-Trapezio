import { onScopeDispose, ref, type Ref } from 'vue'
import {
  clearMatchDraft,
  readMatchDraft,
  writeMatchDraft,
  type MatchDraft,
} from '~/utils/matchDraft'

/**
 * One match card's persisted draft: loaded on setup from localStorage,
 * written on demand (immediately for a selection, debounced by the caller
 * for create-form typing) and cleared when the server accepts the decision.
 * The pure util guards `localStorage`, so this is SSR safe too.
 */

export interface UseMatchDraft {
  draft: Ref<MatchDraft | null>
  /** Store the next draft; a positive `debounceMs` coalesces writes. */
  save: (next: MatchDraft, debounceMs?: number) => void
  /** Write any pending delayed draft now. */
  flush: () => void
  /** Drop the draft from memory and storage (also cancels a pending write). */
  clear: () => void
}

export function useMatchDraft(importId: string, matchId: string): UseMatchDraft {
  const draft = ref<MatchDraft | null>(readMatchDraft(importId, matchId))
  let timer: ReturnType<typeof setTimeout> | undefined

  function cancel(): void {
    if (timer) {
      clearTimeout(timer)
      timer = undefined
    }
  }

  function writeNow(): void {
    cancel()
    if (draft.value) writeMatchDraft(importId, matchId, draft.value)
  }

  function save(next: MatchDraft, debounceMs = 0): void {
    draft.value = next
    if (debounceMs > 0) {
      cancel()
      timer = setTimeout(() => {
        timer = undefined
        if (draft.value) writeMatchDraft(importId, matchId, draft.value)
      }, debounceMs)
      return
    }
    writeNow()
  }

  function flush(): void {
    if (timer) writeNow()
  }

  function clear(): void {
    cancel()
    draft.value = null
    clearMatchDraft(importId, matchId)
  }

  // A pending debounced write (create-form typing) must not be lost when the
  // card unmounts, e.g. switching between the two review stages.
  onScopeDispose(() => {
    if (timer) writeNow()
  })

  return { draft, save, flush, clear }
}
