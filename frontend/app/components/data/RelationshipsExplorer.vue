<script setup lang="ts">
import { useQuery, type EntryKey } from '@pinia/colada'
import type { TreeItem } from '@nuxt/ui'
import type { Invoice, InvoiceCharge, PlacementWithNames } from '~/types'
import { useEntitySearch, type EntitySearchItem } from '~/composables/useEntitySearch'
import { ApiError } from '~/utils/apiError'
import { formatDate, formatMoney, formatPercent } from '~/utils/format'
import { qk } from '~/utils/queryKeys'

/**
 * The Reports page's relationship explorer: pick a client or a candidate
 * (debounced search against `GET /clients` or `GET /candidates`) and see
 * everything connected to it as one read-only expandable tree.
 *
 * Client mode loads the client's placements, subscriptions and invoices,
 * plus the first 20 invoice details to map each placement charge to its
 * invoice. Candidate mode loads the candidate's placements and each
 * client's invoices (cached per client in that lookup) for the same
 * billing child. Every lookup is a `useQuery` under `qk.relationships`,
 * keyed by the mode and selection id so choosing another entity reloads.
 * Placement labels include the placement's role. "Link candidate to
 * client" opens `NewPlacementModal`, preset to the current selection's id
 * when there is one, and refreshes the current tree when a placement is
 * created.
 */

type ExplorerMode = 'client' | 'candidate'

interface SubscriptionRow {
  id: string
  client_id: string
  amount: string
  renewal_day: number
  status: string
}

interface BillingRef {
  invoice: Invoice
  charge: InvoiceCharge
}

interface ClientInvoicesResult {
  invoices: Invoice[]
  billedByPlacement: Map<string, BillingRef>
}

interface CandidatePlacementsResult {
  placements: PlacementWithNames[]
  billedByPlacement: Map<string, BillingRef>
}

const MAX_INVOICE_DETAILS = 20
const PLACEMENT_PAGE_LIMIT = 200
const INVOICE_PAGE_LIMIT = 50

const { api, billing, unwrap } = useApi()

const mode = ref<ExplorerMode>('client')
const modeTabs = [
  { label: 'Client', value: 'client' },
  { label: 'Candidate', value: 'candidate' },
]
const modeTab = computed<string>({
  get: () => mode.value,
  set: (value: string | number) => {
    mode.value = value === 'candidate' ? 'candidate' : 'client'
  },
})

const searchTerm = ref('')
const {
  items: searchItems,
  error: searchError,
  loading: searchLoading,
  onSearch: runSearch,
  dispose: disposeSearch,
} = useEntitySearch({
  search: async (term) => {
    if (mode.value === 'client') {
      const result = await unwrap(api.GET('/clients', { params: { query: { q: term, limit: 20 } } }))
      return result.items.map(client => ({ label: client.name, value: client.id }))
    }
    const result = await unwrap(api.GET('/candidates', { params: { query: { q: term, limit: 20 } } }))
    return result.items.map(candidate => ({
      label: [candidate.first_name, candidate.last_name].filter(Boolean).join(' '),
      value: candidate.id,
    }))
  },
  debounceMs: 250,
  errorMessage: () => (mode.value === 'client'
    ? 'Cannot search clients right now'
    : 'Cannot search candidates right now'),
})

watch(searchTerm, term => runSearch(term))

onBeforeUnmount(disposeSearch)

const selected = ref<EntitySearchItem | null>(null)
const newPlacementOpen = ref(false)

const newPlacementClientId = computed(() =>
  mode.value === 'client' && selected.value ? selected.value.value : undefined)
const newPlacementCandidateId = computed(() =>
  mode.value === 'candidate' && selected.value ? selected.value.value : undefined)

const options = computed<EntitySearchItem[]>(() => {
  const list = [...searchItems.value]
  const current = selected.value
  if (current && !list.some(option => option.value === current.value)) list.unshift(current)
  return list
})

function onSelectOpen(isOpen: boolean): void {
  if (isOpen) runSearch(searchTerm.value)
}

function setSelection(value: unknown): void {
  const id = typeof value === 'string' && value !== '' ? value : undefined
  if (!id) {
    selected.value = null
    return
  }
  const option = searchItems.value.find(entry => entry.value === id)
  if (option) {
    selected.value = option
    return
  }
  const current = selected.value
  selected.value = current && current.value === id
    ? current
    : { label: id, value: id }
}

/** A new mode is a new exploration: cancel a pending search and drop the selection. */
watch(mode, () => {
  disposeSearch()
  selected.value = null
  searchTerm.value = ''
  searchItems.value = []
})

const clientId = computed(() => (mode.value === 'client' ? selected.value?.value ?? '' : ''))
const candidateId = computed(() => (mode.value === 'candidate' ? selected.value?.value ?? '' : ''))

/** The client's invoices (list) plus the placement charges of its first 20 invoice details. */
async function loadClientInvoices(id: string): Promise<ClientInvoicesResult> {
  const list = await unwrap(billing.GET('/invoices', {
    params: { query: { client_id: id, limit: INVOICE_PAGE_LIMIT } },
  }))
  const invoices = list.items
  const detailed = await Promise.all(invoices.slice(0, MAX_INVOICE_DETAILS).map(invoice =>
    unwrap(billing.GET('/invoices/{id}', { params: { path: { id: invoice.id } } }))))
  const billedByPlacement = new Map<string, BillingRef>()
  for (const invoice of detailed) {
    for (const charge of invoice.charges ?? []) {
      if (charge.placement_id && !billedByPlacement.has(charge.placement_id)) {
        billedByPlacement.set(charge.placement_id, { invoice, charge })
      }
    }
  }
  return { invoices, billedByPlacement }
}

const clientPlacements = useQuery<{ items: PlacementWithNames[]; total: number }, ApiError>({
  key: () => [...qk.relationships.client(clientId.value), 'placements'] as EntryKey,
  query: () => unwrap(billing.GET('/placements', {
    params: { query: { client_id: clientId.value, limit: PLACEMENT_PAGE_LIMIT } },
  })),
  enabled: () => clientId.value !== '',
})

const clientSubscriptions = useQuery<{ items: SubscriptionRow[]; total: number }, ApiError>({
  key: () => [...qk.relationships.client(clientId.value), 'subscriptions'] as EntryKey,
  query: () => unwrap(api.GET('/subscriptions', {
    params: { query: { client_id: clientId.value, limit: 50 } },
  })),
  enabled: () => clientId.value !== '',
})

const clientInvoices = useQuery<ClientInvoicesResult, ApiError>({
  key: () => [...qk.relationships.client(clientId.value), 'invoices'] as EntryKey,
  query: () => loadClientInvoices(clientId.value),
  enabled: () => clientId.value !== '',
})

/** The candidate's placements plus each client's first 20 invoice details, loaded once per client. */
async function loadCandidatePlacements(id: string): Promise<CandidatePlacementsResult> {
  const list = await unwrap(billing.GET('/placements', {
    params: { query: { candidate_id: id, limit: PLACEMENT_PAGE_LIMIT } },
  }))
  const placements = list.items
  const clientIds = [...new Set(placements.map(placement => placement.client_id))]
  const byClient = new Map<string, Map<string, BillingRef>>()
  await Promise.all(clientIds.map(async (client) => {
    const result = await loadClientInvoices(client)
    byClient.set(client, result.billedByPlacement)
  }))
  const billedByPlacement = new Map<string, BillingRef>()
  for (const map of byClient.values()) {
    for (const [placementId, ref] of map) billedByPlacement.set(placementId, ref)
  }
  return { placements, billedByPlacement }
}

const candidatePlacements = useQuery<CandidatePlacementsResult, ApiError>({
  key: () => [...qk.relationships.candidate(candidateId.value), 'placements'] as EntryKey,
  query: () => loadCandidatePlacements(candidateId.value),
  enabled: () => candidateId.value !== '',
})

const loadError = computed<ApiError | null>(() => {
  if (!selected.value) return null
  if (mode.value === 'client') {
    return clientPlacements.error.value
      ?? clientSubscriptions.error.value
      ?? clientInvoices.error.value
      ?? null
  }
  return candidatePlacements.error.value ?? null
})

const loading = computed(() => {
  if (!selected.value) return false
  if (mode.value === 'client') {
    return clientPlacements.isLoading.value
      || clientSubscriptions.isLoading.value
      || clientInvoices.isLoading.value
  }
  return candidatePlacements.isLoading.value
})

function retry(): void {
  if (mode.value === 'client') {
    void clientPlacements.refetch()
    void clientSubscriptions.refetch()
    void clientInvoices.refetch()
  } else {
    void candidatePlacements.refetch()
  }
}

/** A placement created from the explorer refreshes the tree on screen. */
function onPlacementCreated(): void {
  if (mode.value === 'client') void clientPlacements.refetch()
  else void candidatePlacements.refetch()
}

function billingChild(placementId: string, billed: Map<string, BillingRef>): TreeItem {
  const ref = billed.get(placementId)
  if (!ref) {
    return {
      key: `placement-${placementId}-billing`,
      label: 'Not invoiced yet',
      icon: 'i-lucide-circle-slash',
    }
  }
  return {
    key: `placement-${placementId}-billing`,
    label: `Billed on ${ref.invoice.number ?? 'draft'} · ${formatMoney(ref.charge.amount)}`,
    icon: 'i-lucide-receipt',
    onSelect: () => { void navigateTo(`/invoices/${ref.invoice.id}`) },
  }
}

function groupNode(key: string, label: string, children: TreeItem[]): TreeItem {
  return {
    key,
    label: `${label} (${children.length})`,
    defaultExpanded: true,
    children: children.length > 0 ? children : [{ key: `${key}-none`, label: 'None' }],
  }
}

function clientPlacementNode(placement: PlacementWithNames, billed: Map<string, BillingRef>): TreeItem {
  const label = [
    placement.candidate_name || placement.candidate_id.slice(0, 8),
    placement.role ?? '—',
    `from ${formatDate(placement.start_date)}`,
    `RAL ${formatMoney(placement.ral)}`,
    `fee ${formatPercent(placement.fee_percentage)}`,
  ].join(' · ')
  return {
    key: `placement-${placement.id}`,
    label,
    muted: placement.account_manager_name ? `· ${placement.account_manager_name}` : '',
    icon: 'i-lucide-briefcase-business',
    onSelect: () => { void navigateTo(`/candidates?edit=${placement.candidate_id}`) },
    children: [billingChild(placement.id, billed)],
  }
}

function candidatePlacementNode(placement: PlacementWithNames, billed: Map<string, BillingRef>): TreeItem {
  const label = [
    placement.client_name || placement.client_id.slice(0, 8),
    placement.role ?? '—',
    `from ${formatDate(placement.start_date)}`,
    `RAL ${formatMoney(placement.ral)}`,
    `fee ${formatPercent(placement.fee_percentage)}`,
  ].join(' · ')
  return {
    key: `placement-${placement.id}`,
    label,
    icon: 'i-lucide-briefcase-business',
    onSelect: () => { void navigateTo(`/clients/${placement.client_id}`) },
    children: [billingChild(placement.id, billed)],
  }
}

function subscriptionNode(subscription: SubscriptionRow): TreeItem {
  return {
    key: `subscription-${subscription.id}`,
    label: `${formatMoney(subscription.amount)} · renewal day ${subscription.renewal_day} · ${subscription.status}`,
    icon: 'i-lucide-repeat',
  }
}

function invoiceNode(invoice: Invoice): TreeItem {
  return {
    key: `invoice-${invoice.id}`,
    label: `${invoice.number ?? 'draft'} · ${invoice.status} · ${formatMoney(invoice.total)}`,
    icon: 'i-lucide-receipt',
    onSelect: () => { void navigateTo(`/invoices/${invoice.id}`) },
  }
}

const treeItems = computed<TreeItem[]>(() => {
  const current = selected.value
  if (!current) return []
  if (mode.value === 'client') {
    const placements = clientPlacements.data.value?.items ?? []
    const billed = clientInvoices.data.value?.billedByPlacement ?? new Map<string, BillingRef>()
    const subscriptions = clientSubscriptions.data.value?.items ?? []
    const invoices = clientInvoices.data.value?.invoices ?? []
    return [{
      key: `client-${current.value}`,
      label: current.label,
      icon: 'i-lucide-building-2',
      defaultExpanded: true,
      onSelect: () => { void navigateTo(`/clients/${current.value}`) },
      children: [
        groupNode(
          `client-${current.value}-placements`,
          'Placements',
          placements.map(placement => clientPlacementNode(placement, billed)),
        ),
        groupNode(
          `client-${current.value}-subscriptions`,
          'Subscriptions',
          subscriptions.map(subscriptionNode),
        ),
        groupNode(
          `client-${current.value}-invoices`,
          'Invoices',
          invoices.map(invoiceNode),
        ),
      ],
    }]
  }
  const data = candidatePlacements.data.value
  const placements = data?.placements ?? []
  const billed = data?.billedByPlacement ?? new Map<string, BillingRef>()
  return [{
    key: `candidate-${current.value}`,
    label: current.label,
    icon: 'i-lucide-user',
    defaultExpanded: true,
    onSelect: () => { void navigateTo(`/candidates?edit=${current.value}`) },
    children: [
      groupNode(
        `candidate-${current.value}-placements`,
        'Placements',
        placements.map(placement => candidatePlacementNode(placement, billed)),
      ),
    ],
  }]
})

function treeKey(item: TreeItem): string {
  return String(item.key ?? item.label ?? '')
}
</script>

<template>
  <div class="flex flex-col gap-4">
    <div class="flex flex-col gap-3">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <UTabs v-model="modeTab" :items="modeTabs" :content="false" />
        <UButton
          color="neutral"
          variant="outline"
          icon="i-lucide-user-plus"
          label="Link candidate to client"
          @click="newPlacementOpen = true"
        />
      </div>
      <USelectMenu
        :model-value="selected?.value"
        v-model:search-term="searchTerm"
        :items="options"
        value-key="value"
        ignore-filter
        :loading="searchLoading"
        :placeholder="mode === 'client' ? 'Search a client' : 'Search a candidate'"
        :aria-label="mode === 'client' ? 'Client' : 'Candidate'"
        class="w-full max-w-md"
        @update:model-value="setSelection"
        @update:open="onSelectOpen"
      />
      <p v-if="searchError" class="text-error text-xs">
        {{ searchError }}
      </p>
    </div>

    <UAlert
      v-if="loadError"
      color="error"
      icon="i-lucide-circle-alert"
      title="Cannot load the relationships"
      :description="loadError.ui.message"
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

    <div v-else-if="loading" class="flex flex-col gap-2">
      <USkeleton v-for="n in 6" :key="n" class="h-8 w-full" />
    </div>

    <UEmpty
      v-else-if="!selected"
      icon="i-lucide-network"
      title="Pick a client or a candidate to see what is connected to it"
    />

    <UTree v-else :items="treeItems" :get-key="treeKey">
      <template #item-label="{ item }">
        <span>{{ item.label }}</span>
        <span v-if="item.muted" class="ms-1 text-muted">{{ item.muted }}</span>
      </template>
    </UTree>
  </div>

  <NewPlacementModal
    v-model:open="newPlacementOpen"
    :client-id="newPlacementClientId"
    :candidate-id="newPlacementCandidateId"
    @created="onPlacementCreated"
  />
</template>
