<script setup lang="ts">
import { useQuery, useQueryCache, type EntryKey } from '@pinia/colada'
import type { TabsItem } from '@nuxt/ui'
import { ApiError } from '~/utils/apiError'
import { importFilterQuery, type ImportTab } from '~/utils/importFilters'
import { qk } from '~/utils/queryKeys'
import type { ImportList } from '~/types'

/**
 * The Imports page (wireframe *Imports · list + upload*): the header's
 * Import button opens a modal with the dropzone, the tabs filter the list
 * and live in the route query so a reload keeps them, and the table is the
 * real `GET /imports`. The list key sits under `qk.imports.all`, so every
 * `gyver_stage` event refreshes the rows.
 */

const PAGE_SIZE = 50
const TAB_VALUES: ImportTab[] = ['all', 'needs', 'completed', 'failed', 'cancelled']

const route = useRoute()
const router = useRouter()
const { api, unwrap } = useApi()

function parseTab(value: unknown): ImportTab {
  return TAB_VALUES.includes(value as ImportTab) ? value as ImportTab : 'all'
}

// `?tab=` and `?page=`: the route is the state, a reload keeps the view.
const tab = computed(() => parseTab(route.query.tab))
const page = computed(() => Math.max(1, Number.parseInt(String(route.query.page ?? ''), 10) || 1))

const activeTab = computed({
  get: () => tab.value,
  set: (value: string | number) => {
    const next = parseTab(value)
    router.replace({ query: { ...route.query, tab: next === 'all' ? undefined : next, page: undefined } })
  },
})

const activePage = computed({
  get: () => page.value,
  set: (value: number) => {
    router.replace({ query: { ...route.query, page: value <= 1 ? undefined : String(value) } })
  },
})

const { data, error, isPending } = useQuery<ImportList, ApiError>({
  key: () => [...qk.imports.all, 'list', tab.value, page.value],
  query: () => unwrap(api.GET('/imports', {
    params: {
      query: {
        ...importFilterQuery(tab.value),
        limit: PAGE_SIZE,
        offset: (page.value - 1) * PAGE_SIZE,
      },
    },
  })),
})

const queryCache = useQueryCache()

/**
 * The alert's Retry: one invalidation of the `qk.imports.all` prefix
 * refetches everything this page shows — the list itself and the
 * "Needs you" count — so a backend that came back heals the whole view,
 * not just the rows.
 */
function retry(): void {
  void queryCache.invalidateQueries({ key: qk.imports.all as EntryKey })
}

// The "Needs you" tab's count badge: one item is enough to read `total`.
const { data: needsYou } = useQuery({
  key: [...qk.imports.all, 'needs-count'],
  query: () => unwrap(api.GET('/imports', { params: { query: { needs_action: true, limit: 1 } } })),
})

const items = computed(() => data.value?.items ?? [])
const total = computed(() => data.value?.total ?? 0)
const importOpen = ref(false)

const tabs = computed<TabsItem[]>(() => [
  { label: 'All', value: 'all' },
  {
    label: 'Needs you',
    value: 'needs',
    badge: (needsYou.value?.total ?? 0) > 0 ? String(needsYou.value?.total) : undefined,
  },
  { label: 'Completed', value: 'completed' },
  { label: 'Failed', value: 'failed' },
  { label: 'Cancelled', value: 'cancelled' },
])
</script>

<template>
  <UDashboardPanel id="imports">
    <template #header>
      <PageHeader title="Imports" class="[&_[data-slot=center]]:flex [&_[data-slot=center]]:flex-1">
        <div class="ms-auto">
          <UButton icon="i-lucide-upload" label="Import" @click="importOpen = true" />
        </div>
      </PageHeader>
      <UDashboardToolbar>
        <UTabs v-model="activeTab" :items="tabs" :content="false" class="w-full" />
      </UDashboardToolbar>
    </template>

    <template #body>
      <UAlert
        v-if="error"
        color="error"
        icon="i-lucide-circle-alert"
        title="Cannot load the imports"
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

      <template v-else>
        <ImportsTable :items="items" :loading="isPending">
          <template #empty>
            No imports in this view. Use Import to add a workbook.
          </template>
        </ImportsTable>
        <div v-if="total > PAGE_SIZE" class="flex justify-center">
          <UPagination
            v-model:page="activePage"
            :total="total"
            :items-per-page="PAGE_SIZE"
            :sibling-count="1"
            show-edges
          />
        </div>
      </template>
    </template>
  </UDashboardPanel>

  <UModal v-model:open="importOpen" title="Import a workbook">
    <template #body>
      <UploadZone @accepted="importOpen = false" />
    </template>
  </UModal>
</template>
