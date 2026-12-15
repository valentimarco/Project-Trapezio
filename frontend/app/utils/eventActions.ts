import type { EntryKey } from '@pinia/colada'
import type { EventAction } from './eventRouting'
import { planImportPatches } from './importPatch'
import { qk } from './queryKeys'

/**
 * What the events plugin does with routed actions, extracted so it stays
 * unit-testable without Pinia Colada or Nuxt UI.
 *
 * The backend replays every stored notification on each connect, and a
 * replayed `gyver_stage` routes to two invalidations each; invalidating per
 * frame would refetch every active import query once per stored event. So
 * invalidations are coalesced: distinct keys are collected and flushed once
 * per microtask. Replay/history frames refresh nothing (queries are fresh at
 * load); the live stream still invalidates.
 */

export type InvalidationKey = readonly unknown[]

/**
 * Collects invalidations and flushes the distinct keys once per microtask.
 * Keys are compared by their JSON form (Pinia Colada's key equality).
 */
export function createInvalidationBatcher(
  flush: (keys: unknown[][]) => void,
  schedule: (callback: () => void) => void = queueMicrotask,
): { add: (key: InvalidationKey) => void } {
  const pending = new Map<string, unknown[]>()
  let scheduled = false

  function run(): void {
    scheduled = false
    if (pending.size === 0) return
    const keys = [...pending.values()]
    pending.clear()
    flush(keys)
  }

  return {
    add(key: InvalidationKey) {
      const id = JSON.stringify(key)
      if (pending.has(id)) return
      pending.set(id, [...key])
      if (!scheduled) {
        scheduled = true
        schedule(run)
      }
    },
  }
}

/** The query-cache surface the applier needs (Pinia Colada's is compatible). */
export interface ActionCacheEntry {
  key: readonly unknown[]
  state: { value: { status: string; data?: unknown } }
}

export interface ActionCache {
  getEntries(filters: { key: EntryKey }): ActionCacheEntry[]
  setQueryData(key: EntryKey, data: unknown): void
  invalidateQueries(options: { key: EntryKey }): unknown
}

export interface EventActionToast {
  add(options: { title: string; color?: string; actions?: { label: string; to?: string }[] }): void
}

export interface ActionApplierDeps {
  queryCache: ActionCache
  toast: EventActionToast
  schedule?: (callback: () => void) => void
  /** The route the user is on now; a toast button that would only reload it is dropped. */
  currentPath?: () => string
}

/**
 * True when a toast's link is the page the user is already on: such a
 * button does nothing useful (the Calculate bubble on `/invoices` toasts
 * "Open" → `/invoices`). A link with a query (`/clients?rules_missing=true`)
 * changes the view, so it is kept.
 */
export function pointsAtCurrentPage(to: string, currentPath: string | undefined): boolean {
  if (!currentPath || to.includes('?') || to.includes('#')) return false
  return to.replace(/\/+$/, '') === currentPath.replace(/\/+$/, '')
}

export interface EventActionApplier {
  apply(actions: EventAction[], options?: { replay?: boolean }): void
  invalidate(key: InvalidationKey): void
}

export function createEventActionApplier(deps: ActionApplierDeps): EventActionApplier {
  const { queryCache, toast } = deps
  const batcher = createInvalidationBatcher((keys) => {
    for (const key of keys) {
      queryCache.invalidateQueries({ key: key as EntryKey })
    }
  }, deps.schedule)

  function invalidate(key: InvalidationKey): void {
    batcher.add(key)
  }

  function apply(actions: EventAction[], options: { replay?: boolean } = {}): void {
    const replay = options.replay === true
    for (const action of actions) {
      if ('invalidate' in action) {
        // Replay/history is hydration of state the page already loaded.
        if (replay) continue
        batcher.add(action.invalidate)
      } else if ('patchImport' in action) {
        // Patch the counters into the cached entries that actually carry
        // this import — and only those. A prefix-wide `setQueriesData`
        // would mark every matching entry a fresh success (wiping error
        // and loading states), so the entries are inspected first and the
        // justified writes go out one `setQueryData` at a time.
        const { id, counters } = action.patchImport
        const cached = queryCache.getEntries({ key: qk.imports.all as EntryKey }).map((entry) => {
          const state = entry.state.value
          return {
            key: entry.key,
            status: state.status,
            data: state.status === 'success' ? state.data : undefined,
          }
        })
        for (const patch of planImportPatches(cached, id, counters)) {
          queryCache.setQueryData(patch.key as EntryKey, patch.data)
        }
      } else if ('toast' in action) {
        toast.add({
          title: action.toast.title,
          color: action.toast.color,
          actions: action.toast.to && !pointsAtCurrentPage(action.toast.to, deps.currentPath?.())
            ? [{ label: action.toast.actionLabel ?? 'Open', to: action.toast.to }]
            : [],
        })
      }
    }
  }

  return { apply, invalidate }
}

/**
 * Fire-and-forget `store.connect()`: a malformed apiUrl rejects the
 * promise, which must not surface as an unhandled rejection. Warn once.
 */
export function fireAndForgetConnect(connect: () => Promise<unknown>, warn: (message: string) => void): void {
  let warned = false
  const report = (error: unknown) => {
    if (warned) return
    warned = true
    const detail = error instanceof Error ? error.message : String(error)
    warn(`[gyver] the event stream could not connect: ${detail}`)
  }
  try {
    void Promise.resolve(connect()).catch(report)
  } catch (error) {
    report(error)
  }
}
