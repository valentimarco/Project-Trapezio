<script setup lang="ts">
import { useQuery, useQueryCache, type EntryKey } from '@pinia/colada'
import type { BreadcrumbItem, TabsItem } from '@nuxt/ui'
import type { Client } from '~/types'
import { ApiError } from '~/utils/apiError'
import { rulesState } from '~/utils/entities'
import { deleteWithConfirm } from '~/utils/inUse'
import { qk } from '~/utils/queryKeys'

/**
 * Client detail (wireframe *Client · details*): breadcrumb, rules badge and
 * Delete in the navbar; Details · Rules · Placements in the toolbar, with
 * the current tab in `?tab=`. Each tab body is its own component, so the
 * next task swaps the two placeholders for the real editors.
 */

const TAB_VALUES = ['details', 'rules', 'placements'] as const
type ClientTab = typeof TAB_VALUES[number]

const route = useRoute()
const router = useRouter()
const { api, billing, unwrap } = useApi()
const queryCache = useQueryCache()
const toast = useToast()
const confirm = useConfirm()

const id = computed(() => String(route.params.id))

const { data: client, error, isPending } = useQuery<Client, ApiError>({
  key: () => qk.clients.one(id.value),
  query: () => unwrap(billing.GET('/clients/{id}', { params: { path: { id: id.value } } })),
})

const notFound = computed(() => error.value?.status === 404)

const tab = computed<ClientTab>(() =>
  TAB_VALUES.includes(route.query.tab as ClientTab) ? route.query.tab as ClientTab : 'details',
)

const activeTab = computed<string>({
  get: () => tab.value,
  set: (value) => {
    const next = TAB_VALUES.includes(value as ClientTab) ? value as ClientTab : 'details'
    void router.replace({
      query: { ...route.query, tab: next === 'details' ? undefined : next },
    })
  },
})

const tabs: TabsItem[] = [
  { label: 'Details', value: 'details' },
  { label: 'Rules', value: 'rules' },
  { label: 'Placements', value: 'placements' },
]

const breadcrumb = computed<BreadcrumbItem[]>(() => [
  { label: 'Clients', to: '/clients' },
  { label: client.value?.name ?? 'Client' },
])

const rules = computed(() => {
  const current = client.value
  if (!current) return { color: 'neutral' as const, label: 'unknown' }
  const status = rulesState(current)
  return {
    color: status === 'configured' ? 'success' as const : status === 'missing' ? 'warning' as const : 'neutral' as const,
    label: status === 'configured' ? 'configured' : status === 'missing' ? 'rules missing' : 'unknown',
  }
})

function retry(): void {
  void queryCache.invalidateQueries({ key: qk.clients.one(id.value) as EntryKey })
}

async function remove(): Promise<void> {
  const current = client.value
  if (!current) return
  try {
    const deleted = await deleteWithConfirm(confirm, {
      title: `Delete “${current.name}”?`,
      description: 'The client is removed. Its placements, subscriptions and invoices must not reference it.',
      run: async () => {
        await unwrap(api.DELETE('/clients/{id}', { params: { path: { id: current.id } } }))
        queryCache.invalidateQueries({ key: qk.clients.all as EntryKey })
        queryCache.invalidateQueries({ key: qk.dashboard as EntryKey })
        toast.add({ title: 'Client deleted', color: 'success' })
      },
    })
    if (deleted) await navigateTo('/clients')
  } catch (err) {
    toast.add({
      title: err instanceof ApiError ? err.ui.message : 'The request failed',
      color: 'error',
    })
  }
}
</script>

<template>
  <UDashboardPanel id="client">
    <template #header>
      <PageHeader>
        <template #title>
          <UBreadcrumb :items="breadcrumb" />
        </template>
        <UBadge v-if="client" :color="rules.color" variant="subtle" :label="rules.label" />
        <UButton
          v-if="client"
          color="error"
          variant="outline"
          icon="i-lucide-trash-2"
          label="Delete"
          @click="remove"
        />
      </PageHeader>
      <UDashboardToolbar v-if="client">
        <UTabs v-model="activeTab" :items="tabs" :content="false" class="w-full" />
      </UDashboardToolbar>
    </template>

    <template #body>
      <USkeleton v-if="isPending && !client" class="h-48 w-full" />

      <UAlert
        v-else-if="error && !notFound"
        color="error"
        icon="i-lucide-circle-alert"
        title="Cannot load the client"
        :description="error.ui.message"
      >
        <template #actions>
          <UButton
            color="neutral"
            variant="outline"
            size="xs"
            icon="i-lucide-refresh-cw"
            label="Retry"
            @click="retry"
          />
        </template>
      </UAlert>

      <UEmpty
        v-else-if="!client"
        icon="i-lucide-building-2"
        title="Client not found"
        description="This client does not exist or was deleted."
        :actions="[{ label: 'Back to clients', to: '/clients', color: 'neutral', variant: 'outline' }]"
      />

      <template v-else>
        <ClientDetailsForm v-if="tab === 'details'" :client="client" />
        <RulesTab v-else-if="tab === 'rules'" :client-id="client.id" :client-name="client.name" />
        <PlacementsTab v-else :client-id="client.id" />
      </template>
    </template>
  </UDashboardPanel>
</template>
