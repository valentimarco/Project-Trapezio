<script setup lang="ts">
import { useQuery, useQueryCache, type EntryKey } from '@pinia/colada'
import type { Client, Dashboard, ImportListItem, Invoice } from '~/types'
import { ApiError } from '~/utils/apiError'
import { buildNeedsYou, sourceOverflow, type NeedsYouItem, type NeedsYouKind, type SourceOverflowInput } from '~/utils/needsYou'
import { qk } from '~/utils/queryKeys'
import { needsRules } from '~/utils/report'

/**
 * Home's "Needs you" list (wireframe *Home* → `UCard · Needs you`).
 *
 * Each of the seven backend sources is its own query under the matching
 * `qk.*` prefix, so existing event invalidations refresh them and one
 * failing source never hides the others. The real backend's `/clients`
 * ignores `?rules_missing` (it returns the generic first page of all
 * clients), so the list is filtered with `needsRules` client-side and the
 * dashboard's `clients_rules_missing` — when loaded — is the truth for
 * how many clients still need rules, including any beyond the loaded page.
 *
 * Each list's backend `total` is kept: rows the 20-per-source cap hides
 * are surfaced under the list (`+N more …`), and the dashboard's failed
 * import / send-failure counts are shown in the card header only when > 0.
 */

const PREVIEW_COUNT = 10

const { api, billing, unwrap } = useApi()
const queryCache = useQueryCache()

const REVIEWS_KEY = [...qk.imports.all, 'home', 'reviews'] as EntryKey
const FAILED_KEY = [...qk.imports.all, 'home', 'failed'] as EntryKey
const CLIENTS_KEY = [...qk.clients.all, 'home', 'rules-missing'] as EntryKey
const BLOCKED_KEY = [...qk.invoices.all, 'home', 'blocked'] as EntryKey
const READY_KEY = [...qk.invoices.all, 'home', 'ready'] as EntryKey
const SEND_FAILED_KEY = [...qk.invoices.all, 'home', 'send-failed'] as EntryKey
const OVERDUE_KEY = [...qk.invoices.all, 'home', 'overdue'] as EntryKey

const SOURCE_KEYS: EntryKey[] = [
  REVIEWS_KEY,
  FAILED_KEY,
  CLIENTS_KEY,
  BLOCKED_KEY,
  READY_KEY,
  SEND_FAILED_KEY,
  OVERDUE_KEY,
]

type InvoiceList = { items: Invoice[]; total: number }
type ImportList = { items: ImportListItem[]; total: number }
type ClientList = { items: Client[]; total: number }

const {
  data: dashboard,
  error: dashboardError,
} = useQuery<Dashboard, ApiError>({
  key: qk.dashboard,
  query: () => unwrap(billing.GET('/dashboard')),
})

const reviewsQuery = useQuery<ImportList, ApiError>({
  key: REVIEWS_KEY,
  query: () => unwrap(api.GET('/imports', { params: { query: { needs_action: true, limit: 20 } } })),
})

const failedQuery = useQuery<ImportList, ApiError>({
  key: FAILED_KEY,
  query: () => unwrap(api.GET('/imports', { params: { query: { status: 'failed', limit: 20 } } })),
})

const clientsQuery = useQuery<ClientList, ApiError>({
  key: CLIENTS_KEY,
  query: async () => {
    const result = await unwrap(billing.GET('/clients', {
      params: { query: { rules_missing: true, limit: 20 } },
    }))
    return { items: result.items.filter(needsRules), total: result.total }
  },
})

const blockedQuery = useQuery<InvoiceList, ApiError>({
  key: BLOCKED_KEY,
  query: () => unwrap(billing.GET('/invoices', { params: { query: { status: 'blocked', limit: 20 } } })),
})

const readyQuery = useQuery<InvoiceList, ApiError>({
  key: READY_KEY,
  query: () => unwrap(billing.GET('/invoices', { params: { query: { status: 'ready_for_review', limit: 20 } } })),
})

const sendFailedQuery = useQuery<InvoiceList, ApiError>({
  key: SEND_FAILED_KEY,
  query: () => unwrap(billing.GET('/invoices', { params: { query: { delivery_status: 'failed', limit: 20 } } })),
})

const overdueQuery = useQuery<InvoiceList, ApiError>({
  key: OVERDUE_KEY,
  query: () => unwrap(billing.GET('/invoices', { params: { query: { overdue: true, limit: 20 } } })),
})

const items = computed<NeedsYouItem[]>(() => buildNeedsYou({
  reviews: reviewsQuery.data.value?.items ?? [],
  failed: failedQuery.data.value?.items ?? [],
  clients: clientsQuery.data.value?.items ?? [],
  blocked: blockedQuery.data.value?.items ?? [],
  ready: readyQuery.data.value?.items ?? [],
  sendFailed: sendFailedQuery.data.value?.items ?? [],
  overdue: overdueQuery.data.value?.items ?? [],
}))

const dashboardReady = computed(() => dashboard.value !== undefined && !dashboardError.value)

const failedRecent = computed(() => {
  if (!dashboardReady.value) return 0
  const count = dashboard.value?.imports_failed_recent
  return typeof count === 'number' && count > 0 ? count : 0
})

const sendFailedCount = computed(() => {
  if (!dashboardReady.value) return 0
  const count = dashboard.value?.invoices?.send_failed
  return typeof count === 'number' && count > 0 ? count : 0
})

const overflowSources = computed<SourceOverflowInput[]>(() => {
  const clientItemsShown = items.value.filter(item => item.kind === 'client_rules').length
  const knownClientsTotal = dashboardReady.value ? dashboard.value?.clients_rules_missing : undefined
  return [
    {
      key: 'reviews',
      label: 'imports need you',
      loaded: reviewsQuery.data.value?.items.length ?? 0,
      total: reviewsQuery.data.value?.total,
      to: '/imports?tab=needs',
    },
    {
      key: 'failed',
      label: 'failed imports',
      loaded: failedQuery.data.value?.items.length ?? 0,
      total: failedQuery.data.value?.total,
      to: '/imports?tab=failed',
    },
    {
      key: 'clients',
      label: 'clients without rules',
      loaded: clientItemsShown,
      total: clientsQuery.data.value?.total,
      knownTotal: knownClientsTotal,
      to: '/clients?rules_missing=true',
    },
    {
      key: 'blocked',
      label: 'blocked invoices',
      loaded: blockedQuery.data.value?.items.length ?? 0,
      total: blockedQuery.data.value?.total,
      to: '/invoices?tab=blocked',
    },
    {
      key: 'ready',
      label: 'invoices ready to send',
      loaded: readyQuery.data.value?.items.length ?? 0,
      total: readyQuery.data.value?.total,
      to: '/invoices?tab=ready',
    },
    {
      key: 'sendFailed',
      label: 'invoices failed to send',
      loaded: sendFailedQuery.data.value?.items.length ?? 0,
      total: sendFailedQuery.data.value?.total,
      to: '/invoices?delivery_status=failed',
    },
    {
      key: 'overdue',
      label: 'overdue invoices',
      loaded: overdueQuery.data.value?.items.length ?? 0,
      total: overdueQuery.data.value?.total,
      to: '/invoices?tab=overdue',
    },
  ]
})

const overflows = computed(() => sourceOverflow(overflowSources.value))

const anyError = computed(() => Boolean(
  reviewsQuery.error.value
  || failedQuery.error.value
  || clientsQuery.error.value
  || blockedQuery.error.value
  || readyQuery.error.value
  || sendFailedQuery.error.value
  || overdueQuery.error.value,
))

const pending = computed(() => [
  reviewsQuery.isPending.value,
  failedQuery.isPending.value,
  clientsQuery.isPending.value,
  blockedQuery.isPending.value,
  readyQuery.isPending.value,
  sendFailedQuery.isPending.value,
  overdueQuery.isPending.value,
].some(Boolean))

const expanded = ref(false)
const visible = computed(() => expanded.value ? items.value : items.value.slice(0, PREVIEW_COUNT))
const nothing = computed(() =>
  !pending.value && !anyError.value && items.value.length === 0 && overflows.value.length === 0,
)

const showAllLabel = computed(() =>
  overflows.value.length > 0
    ? `Show all ${items.value.length} loaded`
    : `See all (${items.value.length})`,
)

function openTarget(to: string): string {
  if (to.startsWith('/invoices')) return 'Invoices'
  if (to.startsWith('/imports')) return 'Imports'
  return 'Clients'
}

const KIND_LABEL: Record<NeedsYouKind, string> = {
  import_review: 'review',
  import_failed: 'failed',
  client_rules: 'new client',
  invoice_blocked: 'blocked',
  invoice_ready: 'ready',
  invoice_send_failed: 'send failed',
  invoice_overdue: 'overdue',
}

function badgeColor(item: NeedsYouItem): 'warning' | 'error' | 'info' | 'primary' {
  return item.color as 'warning' | 'error' | 'info' | 'primary'
}

function retry(): void {
  for (const key of SOURCE_KEYS) {
    void queryCache.invalidateQueries({ key })
  }
}
</script>

<template>
  <UCard>
    <template #header>
      <div class="flex flex-col gap-2">
        <div class="flex items-center justify-between gap-2">
          <span class="font-semibold text-highlighted">Needs you</span>
          <span class="text-sm text-muted">oldest first</span>
        </div>
        <div v-if="failedRecent > 0 || sendFailedCount > 0" class="flex flex-wrap gap-2">
          <ULink v-if="failedRecent > 0" to="/imports?tab=failed">
            <UBadge
              color="error"
              variant="subtle"
              :label="`${failedRecent} failed imports in the last 7 days`"
            />
          </ULink>
          <ULink v-if="sendFailedCount > 0" to="/invoices?delivery_status=failed">
            <UBadge
              color="error"
              variant="subtle"
              :label="`${sendFailedCount} invoices failed to send`"
            />
          </ULink>
        </div>
      </div>
    </template>

    <div class="flex flex-col gap-3">
      <UAlert
        v-if="anyError"
        color="warning"
        icon="i-lucide-triangle-alert"
        title="Some items could not be loaded"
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

      <div v-if="pending && items.length === 0" class="flex flex-col gap-2">
        <USkeleton v-for="n in 4" :key="n" class="h-8 w-full" />
      </div>

      <ul v-else-if="items.length" class="divide-y divide-default">
        <li
          v-for="item in visible"
          :key="`${item.kind}-${item.id}`"
          :data-kind="item.kind"
          :data-id="item.id"
          class="flex items-center gap-3 py-2 first:pt-0 last:pb-0"
        >
          <UBadge :color="badgeColor(item)" variant="subtle" :label="KIND_LABEL[item.kind]" class="shrink-0" />
          <div class="min-w-0 flex-1">
            <p class="truncate text-sm font-medium">
              {{ item.title }}
            </p>
            <p class="truncate text-sm text-muted">
              {{ item.detail }}
            </p>
          </div>
          <UButton
            :to="item.to"
            :label="item.action"
            size="sm"
            variant="outline"
            color="primary"
          />
        </li>
      </ul>

      <div v-if="overflows.length" class="flex flex-col gap-1">
        <p v-for="overflow in overflows" :key="`${overflow.to}-${overflow.label}`" class="text-sm text-muted">
          +{{ overflow.hidden }} more {{ overflow.label }} —
          <ULink :to="overflow.to">open {{ openTarget(overflow.to) }}</ULink>
        </p>
      </div>

      <div v-if="items.length > PREVIEW_COUNT" class="flex justify-center">
        <UButton
          variant="link"
          color="neutral"
          :label="expanded ? 'Show less' : showAllLabel"
          @click="expanded = !expanded"
        />
      </div>

      <UEmpty
        v-if="nothing"
        icon="i-lucide-check-circle"
        title="Nothing needs you right now"
      />
    </div>
  </UCard>
</template>
