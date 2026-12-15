<script setup lang="ts">
import { h, resolveComponent } from 'vue'
import type { TableColumn } from '@nuxt/ui'
import type { SubscriptionDue } from '~/types'
import { useEntityList } from '~/composables/useEntityList'
import { formatDate, formatMoney, plural } from '~/utils/format'
import { qk } from '~/utils/queryKeys'

/**
 * The Reports page's "Subscriptions due" report: active subscriptions with no
 * invoice charge for a period (`GET /reports/subscriptions-due`). The date
 * input is the period's first day in `?period=`; empty means the backend's
 * default (first day of the current month). Rows page 50 at a time and the
 * page is synced to `?page=`.
 */

const PAGE_SIZE = 50

const route = useRoute()
const router = useRouter()
const { billing, unwrap } = useApi()

const ULink = resolveComponent('ULink')

const period = computed<string>(() =>
  typeof route.query.period === 'string' ? route.query.period : '',
)

function setPeriod(value: unknown): void {
  const next = typeof value === 'string' ? value : ''
  void router.replace({
    query: {
      ...route.query,
      period: next || undefined,
      page: undefined,
    },
  })
}

const extra = computed<Record<string, unknown>>(() => (period.value ? { period_start: period.value } : {}))
const initialPage = Math.max(1, Number.parseInt(String(route.query.page ?? ''), 10) || 1)

const list = useEntityList<SubscriptionDue>(
  qk.reports.subscriptionsDue,
  params => unwrap(billing.GET('/reports/subscriptions-due', { params: { query: params as never } })),
  extra,
  { page: initialPage },
)
const { page, items, total, isLoading, error } = list

watch(page, (value) => {
  const routePage = Math.max(1, Number.parseInt(String(route.query.page ?? ''), 10) || 1)
  if (routePage === value) return
  void router.replace({
    query: {
      ...route.query,
      page: value > 1 ? String(value) : undefined,
    },
  })
})

watch(() => route.query.page, () => {
  const next = Math.max(1, Number.parseInt(String(route.query.page ?? ''), 10) || 1)
  if (page.value !== next) page.value = next
})

const columns: TableColumn<SubscriptionDue>[] = [
  {
    accessorKey: 'client_name',
    header: 'Client',
    cell: ({ row }) => h(ULink, {
      to: `/clients/${row.original.client_id}`,
      class: 'font-medium',
    }, () => row.original.client_name || '—'),
  },
  {
    id: 'amount',
    accessorFn: (row: SubscriptionDue) => Number(row.amount),
    header: 'Amount',
    cell: ({ row }) => h('span', { class: 'tabular-nums' }, formatMoney(row.original.amount)),
  },
  {
    accessorKey: 'renewal_day',
    header: 'Renewal day',
    cell: ({ row }) => String(row.original.renewal_day),
  },
  {
    accessorKey: 'period_start',
    header: 'Period start',
    cell: ({ row }) => formatDate(row.original.period_start),
  },
]
</script>

<template>
  <div class="flex flex-col gap-4">
    <div class="flex flex-wrap items-center gap-3">
      <UFormField label="Period start" name="period_start">
        <UInput
          :model-value="period"
          type="date"
          class="w-48"
          @update:model-value="setPeriod"
        />
      </UFormField>
    </div>

    <UAlert
      v-if="error"
      color="error"
      icon="i-lucide-circle-alert"
      title="Cannot load the subscriptions due"
      :description="error.ui.message"
    >
      <template #actions>
        <UButton
          color="neutral"
          variant="outline"
          size="xs"
          icon="i-lucide-refresh-cw"
          label="Retry"
          @click="list.refetch()"
        />
      </template>
    </UAlert>

    <template v-else>
      <p v-if="total > 0" class="text-muted text-sm">
        {{ plural(total, 'subscription') }}
      </p>

      <DataTable
        v-if="items.length > 0 || isLoading"
        :data="items"
        :columns="columns"
        :loading="isLoading && items.length === 0"
        row-key="subscription_id"
      />

      <UEmpty
        v-else
        icon="i-lucide-repeat"
        title="No subscriptions due"
        description="Every active subscription has an invoice charge for this period."
      />

      <div v-if="total > PAGE_SIZE" class="flex justify-center">
        <UPagination
          v-model:page="page"
          :total="total"
          :items-per-page="PAGE_SIZE"
          :sibling-count="1"
          show-edges
        />
      </div>
    </template>
  </div>
</template>
