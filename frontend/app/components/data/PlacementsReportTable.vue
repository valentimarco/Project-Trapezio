<script setup lang="ts">
import { h, resolveComponent } from 'vue'
import type { TableColumn } from '@nuxt/ui'
import type { PlacementWithNames } from '~/types'
import { useEntityList } from '~/composables/useEntityList'
import { formatDate, formatMoney, formatPercent, plural } from '~/utils/format'
import { qk } from '~/utils/queryKeys'

/**
 * The placements report table shared by the Reports page's placement tabs:
 * rows come from `GET /placements` through the billing client with the
 * caller's filters (`extra`: `active`, `unbilled`, `client_id`), 50 per
 * page synced to `?page=`. Candidate, client and account manager are names
 * joined by the backend; the role is shown after the candidate ("—" when
 * null); money, dates and percentages are formatted only. Cells link to the
 * candidate edit panel and the client pages.
 */

const props = withDefaults(defineProps<{
  title?: string
  extra: Record<string, unknown>
  emptyText?: string
}>(), {
  emptyText: 'No placements match this report.',
})

const PAGE_SIZE = 50

const route = useRoute()
const router = useRouter()
const { billing, unwrap } = useApi()

const ULink = resolveComponent('ULink')

const extra = computed<Record<string, unknown>>(() => ({ ...props.extra }))
const initialPage = Math.max(1, Number.parseInt(String(route.query.page ?? ''), 10) || 1)

const list = useEntityList<PlacementWithNames>(
  qk.placements.all,
  params => unwrap(billing.GET('/placements', { params: { query: params as never } })),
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

const columns: TableColumn<PlacementWithNames>[] = [
  {
    accessorKey: 'candidate_name',
    header: 'Candidate',
    cell: ({ row }) => h(ULink, {
      to: `/candidates?edit=${row.original.candidate_id}`,
      class: 'font-medium',
    }, () => row.original.candidate_name || '—'),
  },
  {
    accessorKey: 'role',
    header: 'Role',
    cell: ({ row }) => row.original.role ?? '—',
  },
  {
    accessorKey: 'client_name',
    header: 'Client',
    cell: ({ row }) => h(ULink, {
      to: `/clients/${row.original.client_id}`,
    }, () => row.original.client_name || '—'),
  },
  {
    accessorKey: 'start_date',
    header: 'Start',
    cell: ({ row }) => formatDate(row.original.start_date),
  },
  {
    accessorKey: 'end_date',
    header: 'End',
    cell: ({ row }) => formatDate(row.original.end_date),
  },
  {
    accessorKey: 'ral',
    header: 'RAL',
    cell: ({ row }) => formatMoney(row.original.ral),
  },
  {
    accessorKey: 'fee_percentage',
    header: 'Fee %',
    cell: ({ row }) => formatPercent(row.original.fee_percentage),
  },
  {
    accessorKey: 'account_manager_name',
    header: 'Account manager',
    cell: ({ row }) => row.original.account_manager_name || '—',
  },
]
</script>

<template>
  <div class="flex flex-col gap-4">
    <h2 v-if="title" class="text-base font-semibold">
      {{ title }}
    </h2>

    <UAlert
      v-if="error"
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
          @click="list.refetch()"
        />
      </template>
    </UAlert>

    <template v-else>
      <p v-if="total > 0" class="text-muted text-sm">
        {{ plural(total, 'placement') }}
      </p>

      <DataTable
        v-if="items.length > 0 || isLoading"
        :data="items"
        :columns="columns"
        :loading="isLoading && items.length === 0"
      />

      <UEmpty
        v-else
        icon="i-lucide-briefcase-business"
        :title="emptyText"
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
