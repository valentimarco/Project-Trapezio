<script setup lang="ts">
import type { ClientsCreatedInfo } from '~/stores/events'

/**
 * The flow's "new clients need billing rules" alert, fed by the import's
 * `clients_created` notification (replayed by its own SSE stream). Task 13
 * replaces this with the richer created-clients component.
 */
const props = defineProps<{
  info?: ClientsCreatedInfo
}>()

const title = computed(() => {
  const count = props.info?.count ?? 0
  return count === 1 ? '1 new client needs billing rules' : `${count} new clients need billing rules`
})
</script>

<template>
  <UAlert
    v-if="info && info.count > 0"
    color="info"
    icon="i-lucide-user-plus"
    :title="title"
  >
    <template #actions>
      <UButton
        to="/clients?rules_missing=true"
        color="neutral"
        variant="outline"
        size="xs"
        label="Set rules"
      />
    </template>
  </UAlert>
</template>
