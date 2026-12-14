import { computed, getCurrentScope, onScopeDispose, ref, watch, type Ref } from 'vue'
import { useQuery, type EntryKey } from '@pinia/colada'

/**
 * The shared state of an entity list page (clients, candidates): one search
 * term, one page, a fixed 50-row page, and the page's extra filters.
 *
 * `q` is what the user is typing; the query runs 300 ms after the last
 * keystroke. A new search and a change of the extra filters both start again
 * from page 1 — otherwise a filter would land on a page that no longer
 * exists. The query key carries all of it, so Pinia Colada caches each view
 * separately and an invalidation of the entity's prefix refreshes the one
 * on screen.
 */

/** The API's page size for entity lists. */
export const ENTITY_PAGE_SIZE = 50

/** The query the list sends: `q` only when it has text, then limit/offset and the page's filters. */
export interface EntityListQuery {
  q?: string
  limit: number
  offset: number
  [key: string]: unknown
}

export interface EntityListState {
  q?: string
  page: number
  pageSize?: number
  extra?: Record<string, unknown>
}

/**
 * The fetcher arguments for a list state. Pure, so the paging contract is
 * testable without a query cache: an empty or blank search is omitted, and
 * the extra filters come last (a page may add `rules_missing: true`).
 */
export function listParams(state: EntityListState): EntityListQuery {
  const pageSize = state.pageSize ?? ENTITY_PAGE_SIZE
  const q = state.q?.trim()
  return {
    ...(q ? { q } : {}),
    limit: pageSize,
    offset: (state.page - 1) * pageSize,
    ...(state.extra ?? {}),
  }
}

export interface EntityList<T> {
  q: Ref<string>
  page: Ref<number>
  pageSize: number
  items: Ref<T[]>
  total: Ref<number>
  isLoading: Ref<boolean>
  refetch: () => void
}

export function useEntityList<T>(
  key: unknown[],
  fetcher: (q: EntityListQuery) => Promise<{ items: T[]; total: number }>,
  extra?: Ref<Record<string, unknown>>,
): EntityList<T> {
  const q = ref('')
  const debouncedQ = ref('')
  const page = ref(1)
  const pageSize = ENTITY_PAGE_SIZE

  let timer: ReturnType<typeof setTimeout> | undefined

  function clearTimer(): void {
    if (timer) clearTimeout(timer)
    timer = undefined
  }

  watch(q, (value) => {
    clearTimer()
    timer = setTimeout(() => {
      timer = undefined
      if (debouncedQ.value === value) return
      debouncedQ.value = value
      page.value = 1
    }, 300)
  })

  // A page filter is part of the view, not of the page number: changing it
  // must not leave the user on an offset that no longer has rows.
  if (extra) {
    watch(extra, () => {
      page.value = 1
    }, { deep: true })
  }

  const params = computed(() => listParams({
    q: debouncedQ.value,
    page: page.value,
    pageSize,
    extra: extra?.value,
  }))

  const { data, isLoading, refetch } = useQuery<{ items: T[]; total: number }>({
    key: () => [...key, 'list', debouncedQ.value, page.value, extra?.value ?? {}] as EntryKey,
    query: () => fetcher(params.value),
  })

  const items = computed(() => data.value?.items ?? [])
  const total = computed(() => data.value?.total ?? 0)

  if (getCurrentScope()) onScopeDispose(clearTimer)

  return {
    q,
    page,
    pageSize,
    items,
    total,
    isLoading,
    refetch: () => { void refetch() },
  }
}
