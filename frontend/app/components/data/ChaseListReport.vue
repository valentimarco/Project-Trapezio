<script setup lang="ts">
import { h, resolveComponent } from 'vue'
import type { TableColumn } from '@nuxt/ui'
import type { ChaseItem } from '~/types'
import { useEntityList } from '~/composables/useEntityList'
import { qk } from '~/utils/queryKeys'

/**
 * The Reports page's "Chase list" report: blocked invoices grouped by the
 * account manager of their placements (`GET /reports/chase-list`), already
 * sorted by the backend. Each row links to the client and the invoice and
 * lists the missing items as warning badges.
 */

const PAGE_SIZE = 50

const route = useRoute()
const router = useRouter()
const { billing, unwrap } = useApi()

const UBadge = resolveComponent('UBadge')
const ULink = resolveComponent('ULink')

const initialPage = Math.max(1, Number.parseInt(String(route.query.page ?? ''), 10) || 1)

const list = useEntityList<ChaseItem>(
  qk.reports.chase,
  params => unwrap(billing.GET('/reports/chase-list', { params: { query: params as never } })),
  undefined,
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

function rowKey(row: ChaseItem): string {
  return `${row.invoice_id}-${row.account_manager_id ?? 'none'}`
}

const columns: TableColumn<ChaseItem>[] = [
  {
    accessorKey: 'account_manager_name',
    header: 'Account manager',
    cell: ({ row }) => row.original.account_manager_name || '—',
  },
  {
    accessorKey: 'client_name',
    header: 'Client',
    cell: ({ row }) => h(ULink, {
      to: `/clients/${row.original.client_id}`,
      class: 'font-medium',
    }, () => row.original.client_name || '—'),
  },
  {
    id: 'missing',
    accessorFn: (row: ChaseItem) => (row.missing ?? []).join(', '),
    header: 'Missing',
    cell: ({ row }) => {
      const missing = row.original.missing ?? []
      if (missing.length === 0) return h('span', { class: 'text-muted' }, '—')
      return h('div', { class: 'flex flex-wrap gap-1' }, missing.map(label =>
        h(UBadge, { color: 'warning', variant: 'subtle', size: 'sm', label })))
    },
  },
  {
    id: 'invoice',
    header: 'Invoice',
    cell: ({ row }) => h(ULink, {
      to: `/invoices/${row.original.invoice_id}`,
    }, () => 'Open'),
  },
]
</script>

<template>
  <div class="flex flex-col gap-4">
    <UAlert
      v-if="error"
      color="error"
      icon="i-lucide-circle-alert"
      title="Cannot load the chase list"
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
      <DataTable
        v-if="items.length > 0 || isLoading"
        :data="items"
        :columns="columns"
        :loading="isLoading && items.length === 0"
        :row-key="rowKey"
      />

      <UEmpty
        v-else
        icon="i-lucide-list-checks"
        title="No blocked invoices"
        description="Nothing is waiting for an account manager."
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
