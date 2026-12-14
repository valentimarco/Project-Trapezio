<script setup lang="ts">
import { useQuery, useQueryCache, type EntryKey } from '@pinia/colada'
import type { Dashboard } from '~/types'
import { ApiError } from '~/utils/apiError'
import { qk } from '~/utils/queryKeys'
import { runSummary } from '~/utils/runs'
import { statusColor } from '~/utils/statusColor'

/**
 * Home's last billing run (wireframe *Home* → `UCard · Last billing run`):
 * `runSummary` of the dashboard's own `last_billing_run`, its counts when
 * present, and the shared Calculate now button.
 */
const { billing, unwrap } = useApi()
const queryCache = useQueryCache()

const { data: dashboard, error, isPending } = useQuery<Dashboard, ApiError>({
  key: qk.dashboard,
  query: () => unwrap(billing.GET('/dashboard')),
})

const run = computed(() => dashboard.value?.last_billing_run ?? null)

const counts = computed(() => {
  const c = run.value?.counts
  if (!c) return []
  const parts: string[] = []
  if (typeof c.created === 'number') parts.push(`${c.created} new`)
  if (typeof c.recalculated === 'number') parts.push(`${c.recalculated} recalculated`)
  if (typeof c.blocked === 'number') parts.push(`${c.blocked} blocked`)
  if (typeof c.ready_for_review === 'number') parts.push(`${c.ready_for_review} ready`)
  return parts
})

function retry(): void {
  void queryCache.invalidateQueries({ key: qk.dashboard as EntryKey })
}
</script>

<template>
  <UCard title="Last billing run">
    <USkeleton v-if="isPending && !dashboard" class="h-16 w-full" />

    <UAlert
      v-else-if="error"
      color="error"
      icon="i-lucide-circle-alert"
      title="Cannot load the last run"
      :description="error.ui.message"
    >
      <template #actions>
        <UButton
          color="neutral"
          variant="outline"
          size="xs"
          icon="i-lucide-refresh-cw"
          label="Retry"
          @click="retry()"
        />
      </template>
    </UAlert>

    <div v-else class="flex flex-col gap-3">
      <div class="flex flex-wrap items-center gap-2">
        <UBadge
          v-if="run"
          :color="statusColor('run', run.status)"
          variant="subtle"
          :label="run.status"
        />
        <span class="text-sm">{{ runSummary(run) }}</span>
      </div>
      <p v-if="counts.length" class="text-sm text-muted">
        {{ counts.join(' · ') }}
      </p>
      <div>
        <CalculateNowButton />
      </div>
    </div>
  </UCard>
</template>
