<script setup lang="ts">
/**
 * The Reports page's "Fees due" report: placements whose start date has been
 * reached or is unknown and that are on no invoice yet (`GET /placements?unbilled=true`),
 * with a one-line explanation above the shared placements report table.
 */

const extra: Record<string, unknown> = { unbilled: true }
</script>

<template>
  <div class="flex flex-col gap-4">
    <p class="text-muted text-sm">
      Placements whose start date has been reached or is unknown and that are on no invoice yet.
    </p>
    <PlacementsReportTable
      :extra="extra"
      empty-text="No fees due right now."
    />
  </div>
</template>
