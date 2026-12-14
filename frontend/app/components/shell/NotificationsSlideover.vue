<script setup lang="ts">
import { useQuery, useQueryCache, type EntryKey } from '@pinia/colada'
import { ApiError } from '~/utils/apiError'
import type { WireNotification } from '~/utils/eventRouting'
import { formatDateTime } from '~/utils/format'
import { notificationLink } from '~/utils/notificationLink'
import { qk } from '~/utils/queryKeys'

/**
 * The notification inbox ("Page layouts → Shell"): `GET /notifications`
 * (newest first, the endpoint's contract), an unread dot on each item,
 * "Mark all read" (`POST /notifications/read-all`), and a click that marks
 * one read (`POST /notifications/{id}/read`) and goes where it points.
 * The bell in `PageHeader` opens this slideover through `useOverlay`.
 */
const emit = defineEmits<{ close: [] }>()

const { api, billing, unwrap } = useApi()
const cache = useQueryCache()
const toast = useToast()

const { data: inbox, error, isLoading } = useQuery({
  key: qk.notifications,
  query: () => unwrap(api.GET('/notifications', { params: { query: { limit: 50 } } })),
})

const items = computed(() => inbox.value?.items ?? [])
const loadError = computed(() => (error.value instanceof ApiError ? error.value.ui.message : undefined))

/** Badge colour per kind — the same colours `routeEvent` gives its toasts. */
const KIND_COLOR: Record<WireNotification['kind'], 'success' | 'warning' | 'error' | 'info' | 'neutral'> = {
  review_ready: 'warning',
  matches_ready: 'warning',
  conflicts_ready: 'warning',
  completed: 'success',
  failed: 'error',
  commit_failed: 'error',
  duplicate_upload: 'warning',
  gyver_stage: 'neutral',
  clients_created: 'info',
  billing_run_completed: 'success',
  billing_run_failed: 'error',
  invoice_sent: 'success',
  invoice_send_failed: 'error',
}

const markingAll = ref(false)

/** Reads the inbox and the bell's count back after a mutation. */
async function refreshNotifications() {
  await cache.invalidateQueries({ key: qk.notifications as EntryKey })
}

async function markAllRead() {
  markingAll.value = true
  try {
    await unwrap(billing.POST('/notifications/read-all'))
    await refreshNotifications()
  } catch (e) {
    toast.add({
      title: 'Could not mark all notifications read',
      description: e instanceof ApiError ? e.ui.message : undefined,
      color: 'error',
    })
  } finally {
    markingAll.value = false
  }
}

/** Marks the notification read (when unread) and goes where it points. */
async function open(n: WireNotification) {
  if (!n.read_at) {
    try {
      await unwrap(api.POST('/notifications/{id}/read', { params: { path: { id: n.id } } }))
      await refreshNotifications()
    } catch (e) {
      toast.add({
        title: 'Could not mark the notification read',
        description: e instanceof ApiError ? e.ui.message : undefined,
        color: 'error',
      })
    }
  }
  emit('close')
  const to = notificationLink(n)
  if (to) await navigateTo(to)
}
</script>

<template>
  <USlideover title="Notifications">
    <template #actions>
      <UButton
        label="Mark all read"
        color="neutral"
        variant="ghost"
        :loading="markingAll"
        @click="markAllRead"
      />
    </template>

    <template #body>
      <UAlert
        v-if="error"
        color="error"
        title="Could not load notifications"
        :description="loadError"
      />

      <div v-else-if="items.length" class="flex flex-col gap-1">
        <button
          v-for="n in items"
          :key="n.id"
          type="button"
          class="flex w-full items-center gap-3 rounded-md px-3 py-2.5 text-start hover:bg-elevated/50"
          @click="open(n)"
        >
          <UChip standalone inset :show="!n.read_at" />
          <UBadge :color="KIND_COLOR[n.kind]" variant="subtle">
            {{ n.kind.replaceAll('_', ' ') }}
          </UBadge>
          <span class="flex-1 truncate text-sm">{{ n.title }}</span>
          <span class="shrink-0 text-xs text-muted">{{ formatDateTime(n.created_at) }}</span>
        </button>
      </div>

      <UEmpty
        v-else
        icon="i-lucide-bell"
        :loading="isLoading"
        title="No notifications"
        description="You're all caught up. New notifications will appear here."
      />
    </template>
  </USlideover>
</template>
