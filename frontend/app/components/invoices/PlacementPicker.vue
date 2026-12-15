<script setup lang="ts">
import { useQuery, type EntryKey } from '@pinia/colada'
import type { PlacementWithNames } from '~/types'
import { ApiError } from '~/utils/apiError'
import { formatDate, formatMoney, formatPercent } from '~/utils/format'
import { qk } from '~/utils/queryKeys'

/**
 * The candidates a client can be billed for, as a checklist: the unbilled
 * placements (`GET /placements?unbilled=true`, those whose start date has
 * been reached or is unknown and that are on no invoice yet), each with the
 * candidate's name and role, the start date,
 * the RAL (or a "RAL missing" warning) and the fee percentage. Money and
 * percentages are the backend's strings, formatted for display only.
 *
 * The picker renders nothing until a client is chosen and hides the ids the
 * caller passes in `exclude` (the placements already on the invoice).
 * `refetch` is exposed so a parent can refresh the list after creating a
 * placement by hand.
 */
const props = defineProps<{
  clientId: string | null
  /** Placement ids to hide (already on the invoice). */
  exclude?: string[]
}>()

/** The selected placement ids. */
const selected = defineModel<string[]>({ default: () => [] })

const { billing, unwrap } = useApi()

const { data, error, isLoading, refetch } = useQuery<{ items: PlacementWithNames[], total: number }, ApiError>({
  key: () => [...qk.placements.all, props.clientId ?? '', 'unbilled'] as EntryKey,
  query: () => unwrap(billing.GET('/placements', {
    params: { query: { client_id: props.clientId ?? '', unbilled: true, limit: 200 } },
  })),
  enabled: () => props.clientId !== null && props.clientId !== '',
})

const rows = computed<PlacementWithNames[]>(() => {
  const hidden = new Set(props.exclude ?? [])
  return (data.value?.items ?? []).filter(row => !hidden.has(row.id))
})

const selectedCount = computed(() => rows.value.filter(row => selected.value.includes(row.id)).length)

/** The candidate's name, or the short id when the real API could not join one. */
function candidateLabel(row: PlacementWithNames): string {
  const name = typeof row.candidate_name === 'string' ? row.candidate_name.trim() : ''
  return name !== '' ? name : row.candidate_id.slice(0, 8)
}

function toggle(id: string, checked: boolean): void {
  const ids = new Set(selected.value)
  if (checked) ids.add(id)
  else ids.delete(id)
  selected.value = [...ids]
}

function selectAll(): void {
  const ids = new Set(selected.value)
  for (const row of rows.value) ids.add(row.id)
  selected.value = [...ids]
}

function clear(): void {
  selected.value = []
}

function retry(): void {
  void refetch()
}

defineExpose({ refetch })
</script>

<template>
  <div v-if="clientId" class="flex flex-col gap-3">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <p class="text-sm text-muted">
        {{ selectedCount }} of {{ rows.length }} selected
      </p>
      <div class="flex items-center gap-2">
        <UButton
          color="neutral"
          variant="outline"
          size="xs"
          label="Select all"
          :disabled="rows.length === 0"
          @click="selectAll"
        />
        <UButton
          color="neutral"
          variant="ghost"
          size="xs"
          label="Clear"
          :disabled="selectedCount === 0"
          @click="clear"
        />
      </div>
    </div>

    <USkeleton v-if="isLoading" class="h-24 w-full" />

    <UAlert
      v-else-if="error"
      color="error"
      icon="i-lucide-circle-alert"
      title="Cannot load the placements"
      :description="error.ui.message"
    >
      <template #actions>
        <UButton
          color="neutral"
          variant="outline"
          size="xs"
          icon="i-lucide-refresh-cw"
          label="Retry"
          @click="retry"
        />
      </template>
    </UAlert>

    <p v-else-if="rows.length === 0" class="text-sm text-muted">
      No unbilled placements for this client
    </p>

    <div v-else class="max-h-64 overflow-y-auto rounded-md ring ring-default">
      <ul class="divide-y divide-default">
        <li
          v-for="row in rows"
          :key="row.id"
          class="flex flex-wrap items-center gap-3 px-3 py-2"
        >
          <UCheckbox
            :model-value="selected.includes(row.id)"
            :aria-label="`Bill ${candidateLabel(row)}`"
            @update:model-value="value => toggle(row.id, value === true)"
          />
          <span class="font-medium">{{ candidateLabel(row) }}</span>
          <span v-if="row.role" class="text-sm text-muted">{{ row.role }}</span>
          <span class="text-sm text-muted">{{ formatDate(row.start_date) }}</span>
          <UBadge v-if="typeof row.ral !== 'string'" color="warning" variant="subtle" label="RAL missing" />
          <span v-else class="text-sm tabular-nums">{{ formatMoney(row.ral) }}</span>
          <span class="ms-auto text-sm tabular-nums">{{ formatPercent(row.fee_percentage) }}</span>
        </li>
      </ul>
    </div>
  </div>
</template>
