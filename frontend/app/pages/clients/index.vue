<script setup lang="ts">
import { useQuery, useQueryCache, type EntryKey } from '@pinia/colada'
import { h, resolveComponent } from 'vue'
import type { DropdownMenuItem, TableColumn } from '@nuxt/ui'
import type { Client, InvoiceTemplate } from '~/types'
import { rulesState } from '~/utils/entities'
import { formatPercent } from '~/utils/format'
import { deleteWithConfirm } from '~/utils/inUse'
import { qk } from '~/utils/queryKeys'
import { ApiError } from '~/utils/apiError'

/**
 * Clients (wireframe *Clients · list*): the decorated `GET /clients` list
 * with search, paging, the "Rules missing" filter the Home/report links set
 * through `?rules_missing=true`, and the row menu Edit / Rules / Delete.
 * Clients are created by imports: there is no "New" button.
 */

const PAGE_SIZE = 50

const route = useRoute()
const router = useRouter()
const { api, billing, unwrap } = useApi()
const queryCache = useQueryCache()
const toast = useToast()
const confirm = useConfirm()

const UBadge = resolveComponent('UBadge')
const ULink = resolveComponent('ULink')

/** The route is the state for the filters and the page, so a reload keeps the view. */
const rulesMissing = computed<boolean>({
  get: () => route.query.rules_missing === 'true',
  set: (value) => {
    void router.replace({
      query: {
        ...route.query,
        rules_missing: value ? 'true' : undefined,
        page: undefined,
      },
    })
  },
})

const extra = computed<Record<string, unknown>>(() => (rulesMissing.value ? { rules_missing: true } : {}))

const initialQ = typeof route.query.q === 'string' ? route.query.q : ''
const initialPage = Math.max(1, Number.parseInt(String(route.query.page ?? ''), 10) || 1)

const list = useEntityList<Client>(
  qk.clients.all,
  params => unwrap(billing.GET('/clients', { params: { query: params as never } })),
  extra,
  { q: initialQ, page: initialPage },
)
const { q, debouncedQ, page, items, total, isLoading } = list

// The URL follows the applied search (not the key being typed) and the page.
watch([debouncedQ, page], ([nextQ, nextPage]) => {
  const routeQ = typeof route.query.q === 'string' ? route.query.q : ''
  const routePage = Math.max(1, Number.parseInt(String(route.query.page ?? ''), 10) || 1)
  if (routeQ === nextQ && routePage === nextPage) return
  void router.replace({
    query: {
      ...route.query,
      q: nextQ || undefined,
      page: nextPage > 1 ? String(nextPage) : undefined,
    },
  })
})

// Back/forward or a shared link: the route is applied whole, so the first
// request already carries both q and the page and no page reset happens.
watch(() => [route.query.q, route.query.page], () => {
  const nextQ = typeof route.query.q === 'string' ? route.query.q : ''
  const nextPage = Math.max(1, Number.parseInt(String(route.query.page ?? ''), 10) || 1)
  if (debouncedQ.value === nextQ && page.value === nextPage) return
  list.setSearch(nextQ, { immediate: true, page: nextPage })
})

const filtering = computed(() => q.value.trim() !== '' || rulesMissing.value)

function clearFilters(): void {
  list.setSearch('', { immediate: true, page: 1 })
  void router.replace({
    query: { ...route.query, q: undefined, rules_missing: undefined, page: undefined },
  })
}

/**
 * Templates name the "Template" column. The real backend does not serve
 * them yet, so a missing endpoint is silent: the cell stays `—`.
 */
const { data: templates } = useQuery<{ items: InvoiceTemplate[]; total: number }>({
  key: [...qk.templates.all, 'list', 200],
  query: () => unwrap(billing.GET('/invoice-templates', { params: { query: { limit: 200 } } })),
})

const templateNames = computed(() => new Map(
  (templates.value?.items ?? []).map(template => [template.id, template.name]),
))

type DecoratedClient = Client & {
  rules_configured?: boolean
  template_id?: string | null
  created_by_import_id?: string | null
}

function rulesBadge(client: Client) {
  const state = rulesState(client)
  const color = state === 'configured' ? 'success' : state === 'missing' ? 'warning' : 'neutral'
  const label = state === 'configured' ? 'configured' : state === 'missing' ? 'rules missing' : 'unknown'
  return h(UBadge, { color, variant: 'subtle', label })
}

function templateLabel(client: Client): string {
  const id = (client as DecoratedClient).template_id
  if (id == null) return 'default'
  return templateNames.value.get(id) ?? '—'
}

function createdBy(client: Client) {
  const importId = (client as DecoratedClient).created_by_import_id
  if (!importId) return '—'
  return h(ULink, { to: `/imports/${importId}` }, () => 'import')
}

function open(client: Client): void {
  void navigateTo(`/clients/${client.id}`)
}

function openRules(client: Client): void {
  void navigateTo(`/clients/${client.id}?tab=rules`)
}

async function remove(client: Client): Promise<void> {
  try {
    await deleteWithConfirm(confirm, {
      title: `Delete “${client.name}”?`,
      description: 'The client is removed. Its placements, subscriptions and invoices must not reference it.',
      run: async () => {
        await unwrap(api.DELETE('/clients/{id}', { params: { path: { id: client.id } } }))
        queryCache.invalidateQueries({ key: qk.clients.all as EntryKey })
        queryCache.invalidateQueries({ key: qk.dashboard as EntryKey })
        toast.add({ title: 'Client deleted', color: 'success' })
      },
    })
  } catch (error) {
    toast.add({
      title: error instanceof ApiError ? error.ui.message : 'The request failed',
      color: 'error',
    })
  }
}

function rowMenu(row: { original: Client }): DropdownMenuItem[] {
  const client = row.original
  return [
    { label: 'Edit', icon: 'i-lucide-pencil', onSelect: () => open(client) },
    { label: 'Rules', icon: 'i-lucide-list-checks', onSelect: () => openRules(client) },
    { type: 'separator' },
    {
      label: 'Delete',
      icon: 'i-lucide-trash-2',
      color: 'error',
      onSelect: () => { void remove(client) },
    },
  ]
}

const columns: TableColumn<Client>[] = [
  {
    accessorKey: 'name',
    header: 'Name',
    cell: ({ row }) => h(ULink, { to: `/clients/${row.original.id}`, class: 'font-medium' }, () => row.original.name),
  },
  {
    accessorKey: 'fee_percentage',
    header: 'Fee %',
    cell: ({ row }) => formatPercent(row.original.fee_percentage),
  },
  {
    id: 'rules',
    header: 'Rules',
    cell: ({ row }) => rulesBadge(row.original),
  },
  {
    id: 'template',
    header: 'Template',
    cell: ({ row }) => templateLabel(row.original),
  },
  {
    id: 'created_by',
    header: 'Created by',
    cell: ({ row }) => createdBy(row.original),
  },
  {
    id: 'actions',
    cell: ({ row }) => h(resolveComponent('UDropdownMenu'), {
      items: rowMenu(row),
      content: { align: 'end' },
      'aria-label': `Actions for ${row.original.name}`,
    }, () => h(resolveComponent('UButton'), {
      icon: 'i-lucide-ellipsis-vertical',
      color: 'neutral',
      variant: 'ghost',
      'aria-label': `Actions for ${row.original.name}`,
    })),
  },
]
</script>

<template>
  <UDashboardPanel id="clients">
    <template #header>
      <PageHeader title="Clients">
        <UBadge color="neutral" variant="subtle" :label="String(total)" />
      </PageHeader>
      <UDashboardToolbar>
        <div class="flex flex-wrap items-center gap-3">
          <UInput v-model="q" icon="i-lucide-search" placeholder="Search name…" class="max-w-xs" />
          <USwitch v-model="rulesMissing" label="Rules missing" />
        </div>
      </UDashboardToolbar>
    </template>

    <template #body>
      <UTable
        v-if="items.length > 0 || isLoading"
        :data="items"
        :columns="columns"
        :loading="isLoading && items.length === 0"
      />
      <UEmpty
        v-else-if="filtering"
        icon="i-lucide-search"
        title="No clients match your search/filter"
        description="Try a different name or clear the filters."
      >
        <template #actions>
          <UButton color="neutral" variant="outline" label="Clear filters" @click="clearFilters" />
        </template>
      </UEmpty>
      <UEmpty
        v-else
        icon="i-lucide-building-2"
        title="No clients yet"
        description="They are created by imports."
        :actions="[{ label: 'Open imports', to: '/imports', color: 'neutral', variant: 'outline' }]"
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
  </UDashboardPanel>
</template>
