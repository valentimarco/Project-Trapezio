<script setup lang="ts">
import type { Client } from '~/types'

/**
 * The Rules tab's body. Task 15 replaces this placeholder with the rule
 * builder; the page already renders the tab's own component, so that swap
 * is one line.
 */
defineProps<{
  client: Client
}>()
</script>

<template>
  <div data-tab-placeholder>
    <UEmpty
      icon="i-lucide-list-checks"
      title="Rules editor coming in the next task"
      description="Until then the client's invoices stay blocked when they need rules."
    />
  </div>
</template>
