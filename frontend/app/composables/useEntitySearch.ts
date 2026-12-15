import { ref, type Ref } from 'vue'

/**
 * The lazy, latest-only search behind a match card's entity picker.
 *
 * Nothing runs when the component is set up: `onSearch` is called when the
 * menu opens and whenever the user types, and each call restarts a 300 ms
 * debounce. Every run takes a token; a reply that is no longer the latest is
 * dropped, so a slow older request cannot overwrite the current list. A
 * failed run sets `error` and never throws — the picker shows it inline, no
 * toast per card.
 */

export interface EntitySearchItem {
  label: string
  value: string
}

export interface EntitySearchDeps {
  search(term: string): Promise<EntitySearchItem[]>
  debounceMs?: number
  errorMessage?(error: unknown): string
}

export interface EntitySearch {
  items: Ref<EntitySearchItem[]>
  error: Ref<string | null>
  loading: Ref<boolean>
  onSearch(term: string): void
  runNow(term: string): Promise<void>
  dispose(): void
}

function defaultMessage(error: unknown): string {
  if (typeof error === 'object' && error !== null) {
    const ui = (error as { ui?: { message?: unknown } }).ui
    if (ui && typeof ui.message === 'string') return ui.message
  }
  return error instanceof Error ? error.message : 'Search failed'
}

export function useEntitySearch(deps: EntitySearchDeps): EntitySearch {
  const items = ref<EntitySearchItem[]>([])
  const error = ref<string | null>(null)
  const loading = ref(false)
  const debounceMs = deps.debounceMs ?? 300

  let timer: ReturnType<typeof setTimeout> | undefined
  let latest = 0

  async function runNow(term: string): Promise<void> {
    const token = ++latest
    loading.value = true
    error.value = null
    try {
      const result = await deps.search(term)
      if (token !== latest) return
      items.value = result
    } catch (e) {
      if (token !== latest) return
      error.value = deps.errorMessage?.(e) ?? defaultMessage(e)
    } finally {
      if (token === latest) loading.value = false
    }
  }

  function onSearch(term: string): void {
    if (timer) clearTimeout(timer)
    timer = setTimeout(() => {
      timer = undefined
      void runNow(term)
    }, debounceMs)
  }

  function dispose(): void {
    if (timer) clearTimeout(timer)
    timer = undefined
    latest++
  }

  return { items, error, loading, onSearch, runNow, dispose }
}
