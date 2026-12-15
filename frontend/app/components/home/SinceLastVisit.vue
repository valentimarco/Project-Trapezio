<script setup lang="ts">
import { useQuery, useQueryCache, type EntryKey } from '@pinia/colada'
import type { TimelineItem } from '@nuxt/ui'
import type { Notification } from '~/types'
import { ApiError } from '~/utils/apiError'
import { formatDateTime } from '~/utils/format'
import { notificationLink } from '~/utils/notificationLink'
import { qk } from '~/utils/queryKeys'

/**
 * Home's "Since your last visit" (wireframe *Home* → `UCard › UTimeline`):
 * the unread notifications as a timeline, each linking through
 * `notificationLink`, plus "Mark all read".
 */
const { api, billing, unwrap } = useApi()
const queryCache = useQueryCache()
const toast = useToast()

const KEY = [...qk.notifications, 'home', 'unread'] as EntryKey

type HomeTimelineItem = TimelineItem & { to?: string }

const { data, error, isPending } = useQuery<{ items: Notification[]; total: number }, ApiError>({
  key: KEY,
  query: () => unwrap(api.GET('/notifications', { params: { query: { unread: true, limit: 10 } } })),
})

const items = computed<HomeTimelineItem[]>(() => (data.value?.items ?? []).map(n => ({
  value: n.id,
  date: formatDateTime(n.created_at),
  title: n.title,
  to: notificationLink(n),
})))

function linkOf(item: TimelineItem): string | undefined {
  return (item as HomeTimelineItem).to
}

const markingAll = ref(false)

async function markAllRead(): Promise<void> {
  if (markingAll.value) return
  markingAll.value = true
  try {
    await unwrap(billing.POST('/notifications/read-all'))
    await Promise.all([
      queryCache.invalidateQueries({ key: qk.notifications as EntryKey }),
      queryCache.invalidateQueries({ key: qk.dashboard as EntryKey }),
    ])
  } catch (e) {
    toast.add({
      title: e instanceof ApiError ? e.ui.message : 'Could not mark all notifications read',
      color: 'error',
    })
  } finally {
    markingAll.value = false
  }
}
</script>

<template>
  <UCard>
    <template #header>
      <div class="flex items-center justify-between gap-2">
        <span class="font-semibold text-highlighted">Since your last visit</span>
        <UButton
          label="Mark all read"
          color="neutral"
          variant="ghost"
          size="sm"
          :loading="markingAll"
          :disabled="markingAll || items.length === 0"
          @click="markAllRead()"
        />
      </div>
    </template>

    <USkeleton v-if="isPending && !data" class="h-24 w-full" />

    <UAlert
      v-else-if="error"
      color="error"
      icon="i-lucide-circle-alert"
      title="Cannot load notifications"
      :description="error.ui.message"
    />

    <UEmpty
      v-else-if="items.length === 0"
      icon="i-lucide-bell"
      title="No new notifications"
    />

    <UTimeline v-else :items="items">
      <template #title="{ item }">
        <ULink v-if="linkOf(item)" :to="linkOf(item)!">
          {{ item.title }}
        </ULink>
        <span v-else>{{ item.title }}</span>
      </template>
    </UTimeline>
  </UCard>
</template>
