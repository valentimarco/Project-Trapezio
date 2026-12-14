import { watch, type Ref } from 'vue'
import type { LocationQuery, LocationQueryRaw, RouteLocationNormalizedLoaded, Router } from 'vue-router'
import { clearedQuery } from '../utils/listQuery'

/**
 * The route ↔ list-state sync shared by clients, invoices and candidates:
 *
 * - the URL follows the applied search (not the key being typed) and the
 *   page;
 * - a back/forward or a shared link applies q and the page whole, so the
 *   first request already carries both;
 * - `clearFilters` performs ONE `router.replace` with every filter removed
 *   and lets the route watcher update the list state. Calling `setSearch`
 *   directly before navigating used to trigger the URL-sync watcher with
 *   the OLD query still in the route, racing the clear and losing filters.
 */
export interface ListRouteSyncOptions {
  route: Pick<RouteLocationNormalizedLoaded, 'query'>
  router: Pick<Router, 'replace'>
  debouncedQ: Ref<string>
  page: Ref<number>
  setSearch: (q: string, opts?: { immediate?: boolean; page?: number }) => void
  /** Filter keys removed by `clearFilters` in addition to `q` and `page`. */
  clearKeys: readonly string[]
  /** Values to set after clearing (e.g. invoices return to `tab=all`). */
  clearSet?: Record<string, string | undefined>
}

function queryText(value: unknown): string {
  return typeof value === 'string' ? value : ''
}

function queryPage(value: unknown): number {
  return Math.max(1, Number.parseInt(String(value ?? ''), 10) || 1)
}

export function useListRouteSync(options: ListRouteSyncOptions): { clearFilters: () => void } {
  const { route, router, debouncedQ, page, setSearch } = options

  watch([debouncedQ, page], ([nextQ, nextPage]) => {
    const routeQ = queryText(route.query.q)
    const routePage = queryPage(route.query.page)
    if (routeQ === nextQ && routePage === nextPage) return
    void router.replace({
      query: {
        ...route.query,
        q: nextQ || undefined,
        page: nextPage > 1 ? String(nextPage) : undefined,
      },
    })
  })

  watch(() => [route.query.q, route.query.page], () => {
    const nextQ = queryText(route.query.q)
    const nextPage = queryPage(route.query.page)
    if (debouncedQ.value === nextQ && page.value === nextPage) return
    setSearch(nextQ, { immediate: true, page: nextPage })
  })

  function clearFilters(): void {
    const query = clearedQuery(
      route.query as LocationQuery as Record<string, unknown>,
      ['q', 'page', ...options.clearKeys],
    )
    for (const [key, value] of Object.entries(options.clearSet ?? {})) {
      if (value === undefined) delete query[key]
      else query[key] = value
    }
    void router.replace({ query: query as LocationQueryRaw })
  }

  return { clearFilters }
}
