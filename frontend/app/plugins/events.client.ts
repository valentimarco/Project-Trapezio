import { useQueryCache, type EntryKey } from '@pinia/colada'
import type { Pinia } from 'pinia'
import { watch } from 'vue'
import { useEventsStore } from '../stores/events'
import type { EventAction } from '../utils/eventRouting'
import { qk } from '../utils/queryKeys'
import type { ImportJob } from '~/types'

/**
 * The app side of the event stream: opens the one global connection once
 * and applies what `routeEvent` decided — the store computes the actions
 * (staying unit-testable), this plugin is the only place that touches
 * the query cache and the toaster. It also refetches the dashboard and
 * the notifications when the connection comes back or the tab becomes
 * visible: server state is the truth, so a missed event never hides work.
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
        // Patch the counters into the cached import; when nothing is
        // cached yet the next fetch will be fresher than this event.
        const key = qk.imports.one(action.patchImport.id)
        const current = queryCache.getQueryData<ImportJob>(key)
        if (current) {
          queryCache.setQueryData(key, { ...current, ...action.patchImport.counters })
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
    queryCache.invalidateQueries({ key: qk.dashboard as EntryKey })
    queryCache.invalidateQueries({ key: qk.notifications as EntryKey })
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
