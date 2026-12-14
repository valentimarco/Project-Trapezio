import { useQueryCache, type EntryKey } from '@pinia/colada'
import type { Pinia } from 'pinia'
import { watch } from 'vue'
import { useEventsStore } from '../stores/events'
import { REFETCH_VITAL_KEYS, type EventAction } from '../utils/eventRouting'
import { planImportPatches } from '../utils/importPatch'
import { qk } from '../utils/queryKeys'

/**
 * The app side of the event stream: opens the one global connection once
 * and applies what `routeEvent` decided — the store computes the actions
 * (staying unit-testable), this plugin is the only place that touches
 * the query cache and the toaster. It also refetches the dashboard, the
 * invoices (list and an open detail) and the notifications when the
 * connection comes back or the tab becomes visible: server state is the
 * truth, so a missed event never hides work.
 */
export default defineNuxtPlugin((nuxtApp) => {
  const pinia = nuxtApp.$pinia as Pinia
  const events = useEventsStore(pinia)
  events.connect()

  const queryCache = useQueryCache(pinia)
  const toast = useToast()

  function applyActions(actions: EventAction[]) {
    for (const action of actions) {
      if ('invalidate' in action) {
        queryCache.invalidateQueries({ key: action.invalidate as EntryKey })
      } else if ('patchImport' in action) {
        // Patch the counters into the cached entries that actually carry
        // this import — and only those. A prefix-wide `setQueriesData`
        // would mark every matching entry a fresh success (wiping error
        // and loading states), so the entries are inspected first and the
        // justified writes go out one `setQueryData` at a time.
        const { id, counters } = action.patchImport
        const cached = queryCache.getEntries({ key: qk.imports.all }).map((entry) => {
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
          color: action.toast.color as Parameters<typeof toast.add>[0]['color'],
          actions: action.toast.to ? [{ label: action.toast.actionLabel ?? 'Open', to: action.toast.to }] : [],
        })
      }
    }
  }

  // A live notification changes the inbox and the bell's count (a replay is
  // hydration of what the inbox already served): refetch the notification
  // queries. `routeEvent`'s actions already cover the dashboard.
  events.onEvent((e, replay) => {
    if (e.type === 'notification' && !replay) {
      queryCache.invalidateQueries({ key: qk.notifications as EntryKey })
    }
  })

  events.onActions(applyActions)

  function refetchVitals() {
    for (const key of REFETCH_VITAL_KEYS) {
      queryCache.invalidateQueries({ key: key as EntryKey })
    }
  }

  // Back after a drop: whatever the missed events changed, refetch it.
  watch(() => events.connection, (now, before) => {
    if (now === 'live' && before === 'reconnecting') refetchVitals()
  })

  // Tab visible again: same refetch, the stream may have been throttled.
  document.addEventListener('visibilitychange', () => {
    if (document.visibilityState === 'visible') refetchVitals()
  })
})
