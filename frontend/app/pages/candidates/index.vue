<script setup lang="ts">
import { useQuery, useQueryCache, type EntryKey } from '@pinia/colada'
import { h, resolveComponent } from 'vue'
import type { DropdownMenuItem, TableColumn } from '@nuxt/ui'
import type { Candidate } from '~/types'
import { ApiError } from '~/utils/apiError'
import { editLoadOutcome, hasNoRole, isIncompleteCandidate } from '~/utils/candidates'
import { formatDate } from '~/utils/format'
import { deleteWithConfirm } from '~/utils/inUse'
import { useListRouteSync } from '~/composables/useListRouteSync'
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
const UBadge = resolveComponent('UBadge')
const UTooltip = resolveComponent('UTooltip')
const UIcon = resolveComponent('UIcon')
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

const { clearFilters } = useListRouteSync({
  route,
  router,
  debouncedQ,
  page,
  setSearch: list.setSearch,
  clearKeys: ['filter'],
})

const filtering = computed(() => q.value.trim() !== '')

/** The major filter, as tabs like clients: all candidates or the incomplete ones (`?filter=incomplete`). */
const filterTab = computed({
  get: () => (route.query.filter === 'incomplete' ? 'incomplete' : 'all'),
  set: (value: string | number) => {
    void router.replace({
      query: { ...route.query, filter: value === 'incomplete' ? 'incomplete' : undefined, page: undefined },
    })
  },
})
const filterTabs = [
  { label: 'All', value: 'all' },
  { label: 'Incomplete', value: 'incomplete' },
]

// The API can only search, so this tab narrows the loaded page (50 rows), not the whole list.
const incompleteOnly = computed(() => filterTab.value === 'incomplete')
const rows = computed(() => (incompleteOnly.value ? items.value.filter(isIncompleteCandidate) : items.value))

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

// The report links `?edit=<id>`; any load failure is explained and the
// parameter dropped instead of leaving an open slideover loading forever.
watch(fetchError, (error) => {
  const outcome = editLoadOutcome(error)
  if (!outcome || !editId.value) return
  toast.add({ title: outcome.title, color: outcome.color })
  if (outcome.close) closeEdit()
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
    accessorFn: (candidate: Candidate) => nameOf(candidate),
    header: 'Name',
    cell: ({ row }) => {
      const name = h('span', { class: 'font-medium' }, nameOf(row.original))
      if (!hasNoRole(row.original)) return name
      // No main role means no matching: flag the row where the eye lands first.
      return h('span', { class: 'inline-flex items-center gap-2' }, [
        h(UTooltip, { text: 'No main role set: this candidate cannot be matched' }, () =>
          h(UIcon, { name: 'i-lucide-triangle-alert', class: 'size-4 text-warning' })),
        name,
      ])
    },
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
    accessorKey: 'main_role',
    header: 'Main role',
    accessorFn: (candidate: Candidate) => candidate.main_role ?? null,
    cell: ({ row }) => (hasNoRole(row.original)
      ? h(UBadge, { color: 'warning', variant: 'subtle', label: 'no main role' })
      : row.original.main_role),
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
      size: 'xs',
      'aria-label': `Actions for ${nameOf(row.original)}`,
      onClick: (event: Event) => event.stopPropagation(),
    })),
  },
]
</script>

<template>
  <UDashboardPanel id="candidates">
    <template #header>
      <PageHeader title="Candidates" :count="total" />
      <ListToolbar>
        <template #left>
          <UTabs v-model="filterTab" :items="filterTabs" :content="false" />
        </template>
        <ListSearch v-model="q" placeholder="Search name…" />
      </ListToolbar>
    </template>

    <template #body>
      <p v-if="incompleteOnly && items.length > 0" class="text-muted text-sm">
        Incomplete = no first name, last name or main role. Shown from the {{ items.length }} candidates on this page.
      </p>
      <DataTable
        v-if="rows.length > 0 || isLoading"
        :data="rows"
        :columns="columns"
        :loading="isLoading"
        @row-click="openEdit"
      />
      <UEmpty
        v-else-if="incompleteOnly && items.length > 0"
        icon="i-lucide-circle-check"
        title="No incomplete candidates on this page"
        description="Every candidate loaded here has a first name, last name and main role."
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
