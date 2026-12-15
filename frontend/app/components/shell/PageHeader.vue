<script setup lang="ts">
import { useQuery } from '@pinia/colada'
import { NotificationsSlideover } from '#components'
import { qk } from '~/utils/queryKeys'

/**
 * The page-level navbar contract ("Page layouts"): a title (or the `#title`
 * slot), page actions in the default slot, and the notifications bell on
 * the right. Every page puts this in its `UDashboardPanel`'s `#header`:
 *
 * ```vue
 * <UDashboardPanel id="…">
 *   <template #header><PageHeader title="…">…page actions…</PageHeader></template>
 *   <template #body>…</template>
 * </UDashboardPanel>
 * ```
 */
defineProps<{
  title?: string
  /** A total shown as a muted badge right after the title. */
  count?: number
}>()

const { api, unwrap } = useApi()

// The bell's count: one unread notification is enough to read `total`; while
// the request fails or nothing is unread the chip stays hidden.
const { data: unread } = useQuery({
  key: qk.notificationsUnread,
  query: () => unwrap(api.GET('/notifications', { params: { query: { unread: true, limit: 1 } } })),
})

const unreadCount = computed(() => unread.value?.total ?? 0)

const overlay = useOverlay()

function openNotifications() {
  overlay.create(NotificationsSlideover, { destroyOnClose: true }).open()
}
</script>

<template>
  <UDashboardNavbar>
    <template #title>
      <slot name="title">
        {{ title }}
        <UBadge
          v-if="count !== undefined"
          color="neutral"
          variant="subtle"
          class="ms-2 align-middle"
          :label="String(count)"
        />
      </slot>
    </template>

    <slot />

    <template #right>
      <slot name="actions" />
      <UTooltip text="Notifications">
        <UButton
          color="neutral"
          variant="ghost"
          square
          aria-label="Notifications"
          @click="openNotifications"
        >
          <UChip :text="unreadCount" :show="unreadCount > 0" inset size="2xl">
            <UIcon name="i-lucide-bell" class="size-5 shrink-0" />
          </UChip>
        </UButton>
      </UTooltip>
    </template>
  </UDashboardNavbar>
</template>
