<script setup lang="ts">
/**
 * The Reports page's "Active placements" report: every placement the backend's
 * `active_placements` view still considers active (`GET /placements?active=true`),
 * shown through the shared placements report table.
 */

const extra: Record<string, unknown> = { active: true }
</script>

<template>
  <PlacementsReportTable
    :extra="extra"
    empty-text="No active placements."
  />
</template>
