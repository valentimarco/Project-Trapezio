<script setup lang="ts">
import { useQuery, useQueryCache, type EntryKey } from '@pinia/colada'
import type { Client, ImportListItem, Invoice } from '~/types'
import { ApiError } from '~/utils/apiError'
import { buildNeedsYou, type NeedsYouItem, type NeedsYouKind } from '~/utils/needsYou'
import { qk } from '~/utils/queryKeys'
import { needsRules } from '~/utils/report'

/**
 * Home's "Needs you" list (wireframe *Home* → `UCard · Needs you`).
 *
 * Each of the seven backend sources is its own query under the matching
 * `qk.*` prefix, so existing event invalidations refresh them and one
 * failing source never hides the others. The client-side `needsRules`
 * filter covers the real backend, which ignores `?rules_missing`.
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

const reviewsQuery = useQuery<ImportList, ApiError>({
  key: REVIEWS_KEY,
  query: () => unwrap(api.GET('/imports', { params: { query: { needs_action: true, limit: 20 } } })),
})

const failedQuery = useQuery<ImportList, ApiError>({
  key: FAILED_KEY,
  query: () => unwrap(api.GET('/imports', { params: { query: { status: 'failed', limit: 20 } } })),
})

const clientsQuery = useQuery<Client[], ApiError>({
  key: CLIENTS_KEY,
  query: async () => {
    const result = await unwrap(billing.GET('/clients', {
      params: { query: { rules_missing: true, limit: 20 } },
    }))
    return result.items.filter(needsRules)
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
  clients: clientsQuery.data.value ?? [],
  blocked: blockedQuery.data.value?.items ?? [],
  ready: readyQuery.data.value?.items ?? [],
  sendFailed: sendFailedQuery.data.value?.items ?? [],
  overdue: overdueQuery.data.value?.items ?? [],
}))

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
const nothing = computed(() => !pending.value && !anyError.value && items.value.length === 0)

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
  <UCard title="Needs you" description="oldest first">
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

      <div v-if="items.length > PREVIEW_COUNT" class="flex justify-center">
        <UButton
          variant="link"
          color="neutral"
          :label="expanded ? 'Show less' : `See all (${items.length})`"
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
