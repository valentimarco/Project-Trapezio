<script setup lang="ts">
import type { Client } from '~/types'

/**
 * The Placements tab's body. Task 15 replaces this placeholder with the
 * read-only placements table; the page already renders the tab's own
 * component, so that swap is one line.
 */
defineProps<{
  client: Client
}>()
</script>

<template>
  <div data-tab-placeholder>
    <UEmpty
      icon="i-lucide-briefcase-business"
      title="Placements coming…"
      description="The read-only placements of this client will appear here."
    />
  </div>
</template>
