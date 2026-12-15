<script setup lang="ts">
import { h, resolveComponent } from 'vue'
import { useQueryCache, type EntryKey } from '@pinia/colada'
import type { TableColumn } from '@nuxt/ui'
import type { PlacementWithNames } from '~/types'
import { formatDate, formatMoney, formatPercent } from '~/utils/format'
import { qk } from '~/utils/queryKeys'

/**
 * The Placements tab of a client (wireframe *Client · placements*):
 * read-only table from `GET /placements?client_id=…` through the billing
 * client, whose decorated rows carry the candidate, account manager and
 * client names plus the placement role (shown as "—" when null). When a
 * name is absent (the real backend today) the cell falls back to the short
 * id with the full id in a tooltip — no per-row name fetches here. "Add
 * placement" opens `NewPlacementModal` with the client fixed (special cases
 * only) and invalidates the placements list on success. "Active only" is in
 * the route (`?active=true`) and paging uses the shared 50-row list with the
 * page clamp.
 */

const props = defineProps<{
  clientId: string
}>()

const PAGE_SIZE = 50

type PlacementRow = PlacementWithNames & {
  client_name?: string
  candidate_name?: string
  account_manager_name?: string
}

const route = useRoute()
const router = useRouter()
const { billing, unwrap } = useApi()
const queryCache = useQueryCache()
const newOpen = ref(false)

const UTooltip = resolveComponent('UTooltip')

const active = computed<boolean>({
  get: () => route.query.active === 'true',
  set: (value) => {
    void router.replace({
      query: {
        ...route.query,
        active: value ? 'true' : undefined,
        page: undefined,
      },
    })
  },
})

const extra = computed<Record<string, unknown>>(() => ({
  client_id: props.clientId,
  ...(active.value ? { active: true } : {}),
}))

const initialPage = Math.max(1, Number.parseInt(String(route.query.page ?? ''), 10) || 1)

const list = useEntityList<PlacementRow>(
  qk.placements.all,
  params => unwrap(billing.GET('/placements', { params: { query: params as never } })),
  extra,
  { page: initialPage },
)
const { page, items, total, isLoading } = list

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

function nameOrShortId(name: string | null | undefined, id: string): ReturnType<typeof h> {
  if (typeof name === 'string' && name.trim() !== '') {
    return h('span', { class: 'font-medium' }, name)
  }
  return h(UTooltip, { text: id }, () => h('span', { class: 'font-mono' }, id.slice(0, 8)))
}

function onPlacementCreated(): void {
  void queryCache.invalidateQueries({ key: qk.placements.all as EntryKey })
}

const columns: TableColumn<PlacementRow>[] = [
  {
    id: 'candidate',
    header: 'Candidate',
    cell: ({ row }) => nameOrShortId(row.original.candidate_name, row.original.candidate_id),
  },
  {
    accessorKey: 'role',
    header: 'Role',
    cell: ({ row }) => row.original.role ?? '—',
  },
  {
    id: 'account_manager',
    header: 'Account manager',
    cell: ({ row }) => nameOrShortId(row.original.account_manager_name, row.original.account_manager_id),
  },
  {
    accessorKey: 'signed_at',
    header: 'Signed',
    cell: ({ row }) => formatDate(row.original.signed_at),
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
]
</script>

<template>
  <div class="flex flex-col gap-4">
    <div class="flex items-center justify-end">
      <UButton
        icon="i-lucide-plus"
        label="Add placement"
        @click="newOpen = true"
      />
    </div>

    <UTable
      v-if="items.length > 0 || isLoading"
      :data="items"
      :columns="columns"
      :loading="isLoading && items.length === 0"
    />
    <UEmpty
      v-else
      icon="i-lucide-briefcase-business"
      title="No placements for this client yet"
    />

    <div class="flex flex-wrap items-center gap-3">
      <USwitch
        v-model="active"
        label="Active only"
      />
      <span class="flex-1" />
      <UPagination
        v-if="total > PAGE_SIZE"
        v-model:page="page"
        :total="total"
        :items-per-page="PAGE_SIZE"
        :sibling-count="1"
        show-edges
      />
    </div>

    <NewPlacementModal
      v-model:open="newOpen"
      :client-id="clientId"
      @created="onPlacementCreated"
    />
  </div>
</template>
