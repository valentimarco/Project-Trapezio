<script setup lang="ts">
import { useQuery, useQueryCache, type EntryKey } from '@pinia/colada'
import { h, resolveComponent } from 'vue'
import type { DropdownMenuItem, TableColumn } from '@nuxt/ui'
import type { Candidate } from '~/types'
import { ApiError } from '~/utils/apiError'
import { formatDate } from '~/utils/format'
import { deleteWithConfirm } from '~/utils/inUse'
import { qk } from '~/utils/queryKeys'

/**
 * Candidates (wireframe *Candidates*): search, paging and a table whose
 * rows open the edit slideover. The design chose a panel over a detail
 * page; `?edit=<id>` opens it too, which is the link the import report
 * uses. There is no "New" button: candidates come from imports.
 */

const PAGE_SIZE = 50

const route = useRoute()
const router = useRouter()
const { api, unwrap } = useApi()
const queryCache = useQueryCache()
const toast = useToast()
const confirm = useConfirm()

const UButton = resolveComponent('UButton')
const UDropdownMenu = resolveComponent('UDropdownMenu')

const initialQ = typeof route.query.q === 'string' ? route.query.q : ''
const initialPage = Math.max(1, Number.parseInt(String(route.query.page ?? ''), 10) || 1)

const list = useEntityList<Candidate>(
  qk.candidates.all,
  params => unwrap(api.GET('/candidates', { params: { query: params as never } })),
  undefined,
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

// Back/forward or a shared link: apply q and the page together, so the first
// request is filtered and the debounce cannot reset the page.
watch(() => [route.query.q, route.query.page], () => {
  const nextQ = typeof route.query.q === 'string' ? route.query.q : ''
  const nextPage = Math.max(1, Number.parseInt(String(route.query.page ?? ''), 10) || 1)
  if (debouncedQ.value === nextQ && page.value === nextPage) return
  list.setSearch(nextQ, { immediate: true, page: nextPage })
})

const filtering = computed(() => q.value.trim() !== '')

function clearFilters(): void {
  list.setSearch('', { immediate: true, page: 1 })
  void router.replace({
    query: { ...route.query, q: undefined, page: undefined },
  })
}

const editId = computed(() => {
  const value = route.query.edit
  return typeof value === 'string' && value !== '' ? value : null
})

/** The row already on this page, so opening it needs no request. */
const selected = computed(() => (editId.value ? items.value.find(item => item.id === editId.value) ?? null : null))

const { data: fetched, error: fetchError, isPending: fetching } = useQuery<Candidate, ApiError>({
  key: () => [...qk.candidates.all, 'one', editId.value],
  enabled: () => editId.value !== null && selected.value === null,
  query: () => unwrap(api.GET('/candidates/{id}', { params: { path: { id: editId.value as string } } })),
})

const candidate = computed(() => selected.value ?? fetched.value ?? null)
const editLoading = computed(() => editId.value !== null && candidate.value === null && fetching.value)

const slideoverOpen = computed<boolean>({
  get: () => editId.value !== null,
  set: (value) => {
    if (!value) closeEdit()
  },
})

function closeEdit(): void {
  void router.replace({ query: { ...route.query, edit: undefined } })
}

function openEdit(candidate: Candidate): void {
  void router.replace({ query: { ...route.query, edit: candidate.id } })
}

// The report links `?edit=<id>`; a deleted or wrong id is explained and the
// parameter dropped instead of leaving an open slideover with no record.
watch(fetchError, (error) => {
  if (error?.status === 404 && editId.value) {
    toast.add({ title: 'Candidate not found', color: 'error' })
    closeEdit()
  }
})

function nameOf(candidate: Candidate): string {
  return [candidate.first_name, candidate.last_name].filter(Boolean).join(' ')
}

async function remove(candidate: Candidate): Promise<void> {
  try {
    const deleted = await deleteWithConfirm(confirm, {
      title: `Delete “${nameOf(candidate)}”?`,
      description: 'The candidate is removed. Placements that reference them must not exist.',
      run: async () => {
        await unwrap(api.DELETE('/candidates/{id}', { params: { path: { id: candidate.id } } }))
        queryCache.invalidateQueries({ key: qk.candidates.all as EntryKey })
        toast.add({ title: 'Candidate deleted', color: 'success' })
      },
    })
    if (deleted && editId.value === candidate.id) closeEdit()
  } catch (error) {
    toast.add({
      title: error instanceof ApiError ? error.ui.message : 'The request failed',
      color: 'error',
    })
  }
}

function rowMenu(row: { original: Candidate }): DropdownMenuItem[] {
  const candidate = row.original
  return [
    { label: 'Edit', icon: 'i-lucide-pencil', onSelect: () => openEdit(candidate) },
    { type: 'separator' },
    {
      label: 'Delete',
      icon: 'i-lucide-trash-2',
      color: 'error',
      onSelect: () => { void remove(candidate) },
    },
  ]
}

const columns: TableColumn<Candidate>[] = [
  {
    id: 'name',
    header: 'Name',
    cell: ({ row }) => h('span', { class: 'font-medium' }, nameOf(row.original)),
  },
  {
    accessorKey: 'birth_date',
    header: 'Born',
    cell: ({ row }) => formatDate(row.original.birth_date),
  },
  {
    accessorKey: 'nationality',
    header: 'Nationality',
    cell: ({ row }) => row.original.nationality ?? '—',
  },
  {
    accessorKey: 'role',
    header: 'Role',
    cell: ({ row }) => row.original.role ?? '—',
  },
  {
    id: 'actions',
    cell: ({ row }) => h(UDropdownMenu, {
      items: rowMenu(row),
      content: { align: 'end' },
      'aria-label': `Actions for ${nameOf(row.original)}`,
    }, () => h(UButton, {
      icon: 'i-lucide-ellipsis-vertical',
      color: 'neutral',
      variant: 'ghost',
      'aria-label': `Actions for ${nameOf(row.original)}`,
      onClick: (event: Event) => event.stopPropagation(),
    })),
  },
]
</script>

<template>
  <UDashboardPanel id="candidates">
    <template #header>
      <PageHeader title="Candidates">
        <UBadge color="neutral" variant="subtle" :label="String(total)" />
      </PageHeader>
      <UDashboardToolbar>
        <UInput v-model="q" icon="i-lucide-search" placeholder="Search name…" class="max-w-xs" />
      </UDashboardToolbar>
    </template>

    <template #body>
      <UTable
        v-if="items.length > 0 || isLoading"
        :data="items"
        :columns="columns"
        :loading="isLoading && items.length === 0"
        @select="(_event, row) => openEdit(row.original)"
      />
      <UEmpty
        v-else-if="filtering"
        icon="i-lucide-search"
        title="No candidates match your search"
        description="Try a different name or clear the search."
      >
        <template #actions>
          <UButton color="neutral" variant="outline" label="Clear filters" @click="clearFilters" />
        </template>
      </UEmpty>
      <UEmpty
        v-else
        icon="i-lucide-users"
        title="No candidates yet"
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

      <CandidateSlideover
        v-model:open="slideoverOpen"
        :candidate="candidate"
        :loading="editLoading"
        @saved="closeEdit"
        @deleted="closeEdit"
      />
    </template>
  </UDashboardPanel>
</template>
