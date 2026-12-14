<script setup lang="ts">
import { useQuery, useQueryCache, type EntryKey } from '@pinia/colada'
import type { Dashboard } from '~/types'
import { ApiError } from '~/utils/apiError'
import { formatMoney } from '~/utils/format'
import { qk } from '~/utils/queryKeys'

/**
 * Home's six stat cards (wireframe *Home* → `UPageGrid` of six `UPageCard`s).
 * Every number and money string is the dashboard's own, shown verbatim;
 * the cards link to the matching filtered list tabs.
 */
const { billing, unwrap } = useApi()
const queryCache = useQueryCache()

const { data: dashboard, error, isPending } = useQuery<Dashboard, ApiError>({
  key: qk.dashboard,
  query: () => unwrap(billing.GET('/dashboard')),
})

function countText(value: number | undefined): string {
  return typeof value === 'number' ? String(value) : '—'
}

const cards = computed(() => {
  const d = dashboard.value
  if (!d) return []
  const overdueCount = d.invoices?.overdue
  const overdueHot = typeof overdueCount === 'number' && overdueCount > 0
  return [
    {
      key: 'imports',
      title: countText(d.imports_needs_action),
      description: 'imports need you',
      icon: 'i-lucide-file-up',
      to: '/imports?tab=needs',
      overdue: false,
    },
    {
      key: 'blocked',
      title: countText(d.invoices?.blocked),
      description: 'invoices blocked',
      icon: 'i-lucide-circle-slash',
      to: '/invoices?tab=blocked',
      overdue: false,
    },
    {
      key: 'ready',
      title: countText(d.invoices?.ready_for_review),
      description: 'ready to send',
      icon: 'i-lucide-send',
      to: '/invoices?tab=ready',
      overdue: false,
    },
    {
      key: 'issued',
      title: countText(d.invoices?.issued_unpaid),
      description: `issued unpaid · ${formatMoney(d.invoices?.unpaid_total)}`,
      icon: 'i-lucide-receipt',
      to: '/invoices?tab=issued',
      overdue: false,
    },
    {
      key: 'overdue',
      title: countText(overdueCount),
      description: `overdue · ${formatMoney(d.invoices?.overdue_total)}`,
      icon: 'i-lucide-alarm-clock',
      to: '/invoices?tab=overdue',
      overdue: overdueHot,
    },
    {
      key: 'clients',
      title: countText(d.clients_rules_missing),
      description: 'clients without rules',
      icon: 'i-lucide-building-2',
      to: '/clients?rules_missing=true',
      overdue: false,
    },
  ]
})

function retry(): void {
  void queryCache.invalidateQueries({ key: qk.dashboard as EntryKey })
}
</script>

<template>
  <UAlert
    v-if="error"
    color="error"
    icon="i-lucide-circle-alert"
    title="Cannot load the dashboard"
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

  <UPageGrid v-else-if="isPending && !dashboard" class="sm:grid-cols-2 lg:grid-cols-6">
    <USkeleton v-for="n in 6" :key="n" class="h-24 w-full" />
  </UPageGrid>

  <UPageGrid v-else-if="dashboard" class="sm:grid-cols-2 lg:grid-cols-6">
    <UPageCard
      v-for="card in cards"
      :key="card.key"
      :title="card.title"
      :description="card.description"
      :icon="card.icon"
      :to="card.to"
      :highlight="card.overdue"
      :highlight-color="card.overdue ? 'error' : 'primary'"
      :ui="card.overdue ? { title: 'text-error' } : undefined"
      variant="soft"
    />
  </UPageGrid>
</template>
