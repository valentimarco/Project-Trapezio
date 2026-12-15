import { computed, getCurrentScope, onScopeDispose, ref, watch, type Ref } from 'vue'
import { useQuery, type EntryKey } from '@pinia/colada'
import type { ApiError } from '~/utils/apiError'
import { clampPage } from '~/utils/pagination'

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

/** The view a deep link or a back/forward step starts from: applied at construction, never debounced. */
export interface EntityListInitial {
  q?: string
  page?: number
}

export interface SetSearchOptions {
  /** Also update the query term immediately (route-driven changes), with no debounce. */
  immediate?: boolean
  /** A page to set together with the term; omitted keeps the current page. */
  page?: number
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
  /** The term the current query uses (what the URL should carry). */
  debouncedQ: Ref<string>
  page: Ref<number>
  pageSize: number
  items: Ref<T[]>
  total: Ref<number>
  isLoading: Ref<boolean>
  /** The query's last failure (the page shows its `ui.message` with a Retry). */
  error: Ref<ApiError | null>
  /** Route-driven search/page changes: no debounce unless asked, and no page reset. */
  setSearch: (q: string, opts?: SetSearchOptions) => void
  refetch: () => void
}

export function useEntityList<T>(
  key: unknown[],
  fetcher: (q: EntityListQuery) => Promise<{ items: T[]; total: number }>,
  extra?: Ref<Record<string, unknown>>,
  initial?: EntityListInitial,
): EntityList<T> {
  const initialQ = initial?.q ?? ''
  const q = ref(initialQ)
  const debouncedQ = ref(initialQ)
  const page = ref(Math.max(1, initial?.page ?? 1))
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

  /**
   * Route/back-forward changes arrive whole: set the typed and queried term
   * together (so the first request already carries it) and optionally the
   * page, without the debounce's page reset. A pending keystroke debounce is
   * discarded; the scheduled watch sees the same term and does nothing.
   */
  function setSearch(value: string, opts: SetSearchOptions = {}): void {
    clearTimer()
    q.value = value
    if (opts.page !== undefined) page.value = Math.max(1, opts.page)
    if (opts.immediate) debouncedQ.value = value
  }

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

  const { data, isLoading, error, refetch } = useQuery<{ items: T[]; total: number }, ApiError>({
    key: () => [...key, 'list', debouncedQ.value, page.value, extra?.value ?? {}] as EntryKey,
    query: () => fetcher(params.value),
  })

  const items = computed(() => data.value?.items ?? [])
  const total = computed(() => data.value?.total ?? 0)

  // A delete or a filter can leave the current page past the end. Clamp only
  // once a response exists: `undefined` while a different key loads must not
  // send the user back to page 1.
  watch(() => data.value?.total, (value) => {
    if (typeof value !== 'number') return
    const next = clampPage(page.value, value, pageSize)
    if (next !== page.value) page.value = next
  })

  if (getCurrentScope()) onScopeDispose(clearTimer)

  return {
    q,
    debouncedQ,
    page,
    pageSize,
    items,
    total,
    isLoading,
    error,
    setSearch,
    refetch: () => { void refetch() },
  }
}
