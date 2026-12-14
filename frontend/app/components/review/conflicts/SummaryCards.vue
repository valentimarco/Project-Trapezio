<script setup lang="ts">
import type { ConflictSummary } from '~/utils/conflicts'

/**
 * Review 3's summary (wireframe *Review 3 · diff*: five `UPageCard`).
 *
 * Every number is the backend's: `to_create`, `to_update`, `not_imported`,
 * `already_invoiced` and `blocked`. `blocked` is the sum of the backend's
 * own per-reason counts, listed in a `UPopover` — nothing is derived here.
 */

const props = defineProps<{
  summary: ConflictSummary
}>()

const blockedTotal = computed(() =>
  props.summary.blocked.reduce((total, reason) => total + reason.count, 0),
)

const cards = computed(() => [
  { key: 'to_create', title: String(props.summary.to_create), description: 'to create', icon: 'i-lucide-file-plus-2' },
  { key: 'to_update', title: String(props.summary.to_update), description: 'to update', icon: 'i-lucide-file-pen-line' },
  { key: 'not_imported', title: String(props.summary.not_imported), description: 'not imported', icon: 'i-lucide-file-x-2' },
  { key: 'already_invoiced', title: String(props.summary.already_invoiced), description: 'already invoiced', icon: 'i-lucide-receipt' },
])
</script>

<template>
  <UPageGrid class="sm:grid-cols-2 lg:grid-cols-5">
    <UPageCard
      v-for="card in cards"
      :key="card.key"
      :title="card.title"
      :description="card.description"
      :icon="card.icon"
      variant="soft"
    />

    <UPopover>
      <UPageCard
        :title="String(blockedTotal)"
        description="blocked"
        icon="i-lucide-circle-slash"
        variant="soft"
        highlight
        highlight-color="error"
        class="cursor-pointer"
      />

      <template #content>
        <div class="w-64 space-y-2 p-3">
          <p class="text-sm font-medium">
            Blocked records
          </p>
          <ul v-if="summary.blocked.length" class="space-y-1">
            <li
              v-for="reason in summary.blocked"
              :key="reason.reason"
              class="flex items-start justify-between gap-3 text-sm"
            >
              <span class="text-muted">{{ reason.reason }}</span>
              <UBadge color="warning" variant="subtle" :label="String(reason.count)" />
            </li>
          </ul>
          <p v-else class="text-muted text-sm">
            No blocked records.
          </p>
        </div>
      </template>
    </UPopover>
  </UPageGrid>
</template>
