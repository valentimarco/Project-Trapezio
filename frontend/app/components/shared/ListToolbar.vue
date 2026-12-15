<script setup lang="ts">
/**
 * The one toolbar every list page uses (under `PageHeader`): tabs or other
 * left-hand controls in the `left` slot, filters and search in the default
 * slot, always pushed to the right edge. Keeps invoices, imports, clients,
 * candidates, templates and the Reports page visually identical.
 */
</script>

<template>
  <UDashboardToolbar>
    <div class="flex w-full flex-wrap items-center gap-3">
      <slot name="left" />
      <div class="ms-auto flex flex-wrap items-center gap-3">
        <slot />
      </div>
      <slot name="below" />
    </div>
  </UDashboardToolbar>
</template>
