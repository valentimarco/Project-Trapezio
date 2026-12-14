<script setup lang="ts">
import { useQuery } from '@pinia/colada'
import { navItems } from '~/utils/navItems'
import { qk } from '~/utils/queryKeys'

/**
 * The app shell ("Page layouts → Shell"), after the official Nuxt UI
 * dashboard template: a collapsible, resizable sidebar with the nav and
 * its needs-you badges, the SSE state and the color mode in its footer,
 * and one `UDashboardPanel` per page in the slot.
 */
const { billing, unwrap } = useApi()

// The needs-you counts behind the sidebar's badges. Until the billing API
// exists (Task 6's mocks) this query errors: no badges, no crash, no toast.
const { data: dashboard } = useQuery({
  key: qk.dashboard,
  query: () => unwrap(billing.GET('/dashboard')),
})

const items = computed(() => navItems(dashboard.value))

const events = useEventsStore()
</script>

<template>
  <UDashboardGroup unit="rem">
    <UDashboardSidebar id="default" collapsible resizable>
      <template #header="{ collapsed }">
        <span v-if="!collapsed" class="font-semibold text-highlighted truncate">gyver</span>
        <UDashboardSidebarCollapse :class="collapsed ? '' : 'ms-auto'" />
      </template>

      <template #default="{ collapsed }">
        <UNavigationMenu
          :collapsed="collapsed"
          :items="items"
          orientation="vertical"
          tooltip
        />
      </template>

      <template #footer="{ collapsed }">
        <ConnectionBadge v-if="!collapsed" :state="events.connection" />
        <MockBadge v-if="!collapsed" />
        <UColorModeButton />
      </template>
    </UDashboardSidebar>

    <slot />
  </UDashboardGroup>
</template>
