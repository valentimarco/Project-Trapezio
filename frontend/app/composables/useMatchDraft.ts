import { computed, onScopeDispose, type ComputedRef } from 'vue'
import { useMatchDraftsStore } from '~/stores/matchDrafts'
import type { MatchDraft } from '~/utils/matchDraft'

/**
 * One match card's view of its draft in the `matchDrafts` store: loaded from
 * localStorage on setup, saved in the store and to storage on every call (a
 * positive `debounceMs`, used for create-form typing, only delays the
 * storage write; the store copy is always current) and cleared when the
 * server accepts the decision.
 */

export interface UseMatchDraft {
  draft: ComputedRef<MatchDraft | null>
  /** Store the next draft; a positive `debounceMs` coalesces the storage write. */
  save: (next: MatchDraft, debounceMs?: number) => void
  /** Write any pending delayed draft to storage now. */
  flush: () => void
  /** Drop the draft from the store and storage (also cancels a pending write). */
  clear: () => void
}

export function useMatchDraft(importId: string, matchId: string): UseMatchDraft {
  const store = useMatchDraftsStore()
  store.hydrate(importId, matchId)

  const draft = computed(() => store.get(importId, matchId))
  let timer: ReturnType<typeof setTimeout> | undefined

  function cancel(): void {
    if (timer) {
      clearTimeout(timer)
      timer = undefined
    }
  }

  function save(next: MatchDraft, debounceMs = 0): void {
    if (debounceMs > 0) {
      store.set(importId, matchId, next, false)
      cancel()
      timer = setTimeout(() => {
        timer = undefined
        store.persist(importId, matchId)
      }, debounceMs)
      return
    }
    cancel()
    store.set(importId, matchId, next)
  }

  function flush(): void {
    if (!timer) return
    cancel()
    store.persist(importId, matchId)
  }

  function clear(): void {
    cancel()
    store.clear(importId, matchId)
  }

  // A pending debounced write (create-form typing) must not be lost when the
  // card unmounts, e.g. switching between the two review stages.
  onScopeDispose(flush)

  return { draft, save, flush, clear }
}
