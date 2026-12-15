import { useQueryCache, type EntryKey } from '@pinia/colada'
import type { Pinia } from 'pinia'
import { watch } from 'vue'
import { useEventsStore } from '../stores/events'
import { createEventActionApplier, fireAndForgetConnect } from '../utils/eventActions'
import { REFETCH_VITAL_KEYS } from '../utils/eventRouting'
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
  fireAndForgetConnect(() => events.connect(), message => console.warn(message))

  const queryCache = useQueryCache(pinia)
  const toast = useToast()
  const router = useRouter()
  const applier = createEventActionApplier({
    queryCache,
    currentPath: () => router.currentRoute.value.path,
    toast: {
      add: (o) => {
        toast.add({
          title: o.title,
          color: o.color as Parameters<typeof toast.add>[0]['color'],
          actions: o.actions ?? [],
        })
      },
    },
  })

  // A live notification changes the inbox and the bell's count (a replay is
  // hydration of what the inbox already served): refetch the notification
  // queries. `routeEvent`'s actions already cover the dashboard.
  events.onEvent((e, replay) => {
    if (e.type === 'notification' && !replay) {
      applier.invalidate(qk.notifications)
    }
  })

  events.onActions((actions, _e, replay) => applier.apply(actions, { replay }))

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
