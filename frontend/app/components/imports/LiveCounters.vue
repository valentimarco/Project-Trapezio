<script setup lang="ts">
import type { ProgressGroupItem } from '@nuxt/ui'
import type { ImportJob } from '~/types'

/**
 * The flow's live counters (design, "Imports → Flow"): chunks while the
 * pipeline processes the file, commit records while committing, and the
 * row split (valid / needs review / error) once any row was processed.
 * Percentages are integer row/record counts, never money.
 */
const props = defineProps<{
  job: ImportJob
}>()

function percent(done: number, total: number): number {
  return total > 0 ? Math.floor((done * 100) / total) : 0
}

const chunk = computed(() => {
  const total = props.job.total_chunks ?? 0
  if (props.job.status !== 'processing' || total <= 0) return null
  return { done: props.job.done_chunks, total, value: percent(props.job.done_chunks, total) }
})

const commit = computed(() => {
  const total = props.job.total_records ?? 0
  const status = props.job.status
  if ((status !== 'committing' && status !== 'commit_queued') || total <= 0) return null
  return { done: props.job.committed_records, total, value: percent(props.job.committed_records, total) }
})

const rowTotal = computed(() => props.job.valid_rows + props.job.needs_review_rows + props.job.error_rows)

const rows = computed<ProgressGroupItem[]>(() => [
  { label: 'valid', value: props.job.valid_rows, color: 'success' },
  { label: 'needs review', value: props.job.needs_review_rows, color: 'warning' },
  { label: 'error', value: props.job.error_rows, color: 'error' },
])

const showRows = computed(() => props.job.processed_rows > 0)
const visible = computed(() => !!chunk.value || !!commit.value || showRows.value)
</script>

<template>
  <div v-if="visible" class="grid gap-4 sm:grid-cols-2">
    <div v-if="chunk" class="space-y-2">
      <div class="flex items-baseline justify-between gap-2 text-sm">
        <span>Chunks</span>
        <span class="text-muted">{{ chunk.done }} / {{ chunk.total }}</span>
      </div>
      <UProgress :model-value="chunk.value" color="info" />
    </div>

    <div v-if="commit" class="space-y-2">
      <div class="flex items-baseline justify-between gap-2 text-sm">
        <span>Records</span>
        <span class="text-muted">{{ commit.done }} / {{ commit.total }}</span>
      </div>
      <UProgress :model-value="commit.value" color="info" />
    </div>

    <div v-if="showRows" class="space-y-2 sm:col-span-2">
      <div class="text-sm">
        Rows
      </div>
      <UProgressGroup :items="rows" :max="rowTotal" size="sm">
        <template #item-trailing="{ item }">
          {{ item?.value }}
        </template>
      </UProgressGroup>
    </div>
  </div>
</template>
