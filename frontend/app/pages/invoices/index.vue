<script setup lang="ts">
import { useQuery, useQueryCache, type EntryKey } from '@pinia/colada'
import type { TabsItem } from '@nuxt/ui'
import type { Invoice } from '~/types'
import { useEntityList } from '~/composables/useEntityList'
import { useEntitySearch, type EntitySearchItem } from '~/composables/useEntitySearch'
import {
  INVOICE_TABS,
  invoiceTabCounts,
  invoiceTabQuery,
  normalizeTab,
  type InvoiceTab,
} from '~/utils/invoiceTabs'
import { qk } from '~/utils/queryKeys'
import { latestRunKey, runSummary } from '~/utils/runs'

/**
 * Invoices (wireframe *Invoices · list*): the billing run's output, filtered
 * by status tabs, client, search, "Has missing" and "Send failed". The route
 * is the state for every filter and the page, so a reload keeps the view.
 * Invoices are produced by the backend's calculation: there is no "New" button.
 *
 * Nothing billing-related is computed here: the tabs only choose the
 * backend's own query parameters and the badges are the dashboard's numbers.
 */

const PAGE_SIZE = 50

const route = useRoute()
const router = useRouter()
const { billing, unwrap } = useApi()
const queryCache = useQueryCache()

function queryString(value: unknown): string {
  return typeof value === 'string' ? value : ''
}

// `?tab=` defaults to Blocked (never All) when missing or invalid.
const tab = computed<InvoiceTab>(() => normalizeTab(route.query.tab))
const clientId = computed(() => queryString(route.query.client_id) || undefined)
const hasMissing = computed(() => route.query.has_missing === 'true')
const sendFailed = computed(() => route.query.delivery_status === 'failed')

const activeTab = computed({
  get: () => tab.value,
  set: (value: string | number) => {
    const next = normalizeTab(value)
    void router.replace({
      query: { ...route.query, tab: next === 'blocked' ? undefined : next, page: undefined },
    })
  },
})

/** The tab's status/overdue plus the toolbar's filters, sent as the API's query. */
const extra = computed<Record<string, unknown>>(() => ({
  ...invoiceTabQuery(tab.value),
  ...(clientId.value ? { client_id: clientId.value } : {}),
  ...(hasMissing.value ? { has_missing: true } : {}),
  ...(sendFailed.value ? { delivery_status: 'failed' } : {}),
}))

const initialQ = queryString(route.query.q)
const initialPage = Math.max(1, Number.parseInt(String(route.query.page ?? ''), 10) || 1)

const list = useEntityList<Invoice>(
  qk.invoices.all,
  params => unwrap(billing.GET('/invoices', { params: { query: params as never } })),
  extra,
  { q: initialQ, page: initialPage },
)
const { q, debouncedQ, page, items, total, isLoading, error } = list

// The URL follows the applied search (not the key being typed) and the page.
watch([debouncedQ, page], ([nextQ, nextPage]) => {
  const routeQ = queryString(route.query.q)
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
  const nextQ = queryString(route.query.q)
  const nextPage = Math.max(1, Number.parseInt(String(route.query.page ?? ''), 10) || 1)
  if (debouncedQ.value === nextQ && page.value === nextPage) return
  list.setSearch(nextQ, { immediate: true, page: nextPage })
})

// The dashboard's invoice counters: the tab badges, shown only where the
// backend gave a number (`paid` and `all` get none).
const { data: dashboard } = useQuery({
  key: qk.dashboard,
  query: () => unwrap(billing.GET('/dashboard')),
})

const counts = computed(() => invoiceTabCounts(dashboard.value))

const tabs = computed<TabsItem[]>(() => INVOICE_TABS.map((entry) => {
  const count = counts.value[entry.value]
  return {
    label: entry.label,
    value: entry.value,
    badge: count === undefined ? undefined : String(count),
  }
}))

// The navbar's one-line last-run summary. The button writes the same key,
// so a start shows immediately.
const { data: latestRunData } = useQuery({
  key: latestRunKey,
  query: () => unwrap(billing.GET('/billing-runs', { params: { query: { limit: 1 } } })),
})
const lastRun = computed(() => latestRunData.value?.items?.[0] ?? null)

// "No invoices at all" vs "this view is empty": the unfiltered total.
const { data: allInvoices } = useQuery({
  key: [...qk.invoices.all, 'total'],
  query: () => unwrap(billing.GET('/invoices', { params: { query: { limit: 1 } } })),
})
const hasAnyInvoices = computed(() => (allInvoices.value?.total ?? 0) > 0)

function clearFilters(): void {
  list.setSearch('', { immediate: true, page: 1 })
  // The empty tab itself is why the view is empty, so clearing returns to All.
  void router.replace({
    query: {
      ...route.query,
      q: undefined,
      page: undefined,
      tab: 'all',
      client_id: undefined,
      has_missing: undefined,
      delivery_status: undefined,
    },
  })
}

function retry(): void {
  void queryCache.invalidateQueries({ key: qk.invoices.all as EntryKey })
  void queryCache.invalidateQueries({ key: qk.dashboard as EntryKey })
}

// -- client filter ---------------------------------------------------------
// The picker searches the decorated `GET /clients` 300 ms after typing; the
// selected id is resolved to its name with `GET /clients/{id}` when the
// search does not include it, so a deep link shows the name, not an id.

const clientSearch = ref('')
const resolvedClientNames = ref<Record<string, string>>({})

const {
  items: clientSearchItems,
  error: clientFilterError,
  loading: clientsLoading,
  onSearch: searchClients,
  dispose: disposeClientSearch,
} = useEntitySearch({
  search: async (term) => {
    const result = await unwrap(billing.GET('/clients', { params: { query: { q: term, limit: 20 } } }))
    return result.items.map(client => ({ label: client.name, value: client.id }))
  },
  debounceMs: 300,
  errorMessage: () => 'Cannot search clients right now',
})

watch(clientSearch, term => searchClients(term))

onBeforeUnmount(disposeClientSearch)

function onClientsOpen(open: boolean): void {
  if (open) searchClients(clientSearch.value)
}

const clientOptions = computed<EntitySearchItem[]>(() => {
  const options = [...clientSearchItems.value]
  const id = clientId.value
  if (id && !options.some(option => option.value === id)) {
    options.unshift({ label: resolvedClientNames.value[id] ?? id, value: id })
  }
  return options
})

async function resolveClient(id: string): Promise<void> {
  if (resolvedClientNames.value[id]) return
  if (clientSearchItems.value.some(option => option.value === id)) return
  try {
    const client = await unwrap(billing.GET('/clients/{id}', { params: { path: { id } } }))
    resolvedClientNames.value = { ...resolvedClientNames.value, [id]: client.name }
  } catch {
    // Silent: the picker keeps the id until a search finds the name.
  }
}

watch(clientId, (id) => {
  if (id) void resolveClient(id)
}, { immediate: true })

function setClientFilter(value: unknown): void {
  const id = typeof value === 'string' && value !== '' ? value : undefined
  void router.replace({ query: { ...route.query, client_id: id, page: undefined } })
}

const missingFilter = computed({
  get: () => hasMissing.value,
  set: (value: boolean) => {
    void router.replace({
      query: { ...route.query, has_missing: value ? 'true' : undefined, page: undefined },
    })
  },
})

const failedFilter = computed({
  get: () => sendFailed.value,
  set: (value: boolean) => {
    void router.replace({
      query: { ...route.query, delivery_status: value ? 'failed' : undefined, page: undefined },
    })
  },
})
</script>

<template>
  <UDashboardPanel id="invoices">
    <template #header>
      <PageHeader title="Invoices">
        <span class="text-muted text-sm">{{ runSummary(lastRun) }}</span>
        <CalculateNowButton />
      </PageHeader>
      <UDashboardToolbar>
        <div class="flex w-full flex-wrap items-center gap-3">
          <UTabs v-model="activeTab" :items="tabs" :content="false" />
          <div class="ms-auto flex flex-wrap items-center gap-3">
            <USelectMenu
              :model-value="clientId"
              v-model:search-term="clientSearch"
              :items="clientOptions"
              value-key="value"
              ignore-filter
              clear
              :loading="clientsLoading"
              placeholder="All clients"
              aria-label="Filter by client"
              class="w-56"
              @update:model-value="setClientFilter"
              @update:open="onClientsOpen"
            />
            <UInput
              v-model="q"
              icon="i-lucide-search"
              placeholder="Search client or number…"
              class="w-60"
            />
            <USwitch v-model="missingFilter" label="Has missing" />
            <USwitch v-model="failedFilter" label="Send failed" />
          </div>
          <p v-if="clientFilterError" class="w-full text-error text-xs">{{ clientFilterError }}</p>
        </div>
      </UDashboardToolbar>
    </template>

    <template #body>
      <UAlert
        v-if="error"
        color="error"
        icon="i-lucide-circle-alert"
        title="Cannot load the invoices"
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
        <InvoicesTable
          v-if="items.length > 0 || isLoading"
          :items="items"
          :loading="isLoading"
        />
        <UEmpty
          v-else-if="!hasAnyInvoices"
          icon="i-lucide-receipt"
          title="No invoices yet"
          description="They appear after the first calculation."
        >
          <template #actions>
            <CalculateNowButton />
          </template>
        </UEmpty>
        <UEmpty
          v-else
          icon="i-lucide-search"
          title="No invoices match these filters"
          description="Try another tab or clear the filters."
        >
          <template #actions>
            <UButton color="neutral" variant="outline" label="Clear filters" @click="clearFilters()" />
          </template>
        </UEmpty>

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
    </template>
  </UDashboardPanel>
</template>
