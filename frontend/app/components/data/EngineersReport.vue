<script setup lang="ts">
import { useEntitySearch, type EntitySearchItem } from '~/composables/useEntitySearch'

/**
 * The Reports page's "Engineers at a client" report: a searchable client
 * picker (debounced `GET /clients`, the same lazy search as New invoice)
 * above the active placements of the chosen client
 * (`GET /placements?active=true&client_id=…`). Until a client is picked it
 * shows an empty prompt instead of loading a report.
 */

const { api, unwrap } = useApi()

const clientSearch = ref('')
const {
  items: clientItems,
  error: clientsError,
  loading: clientsLoading,
  onSearch: searchClients,
  dispose: disposeClientSearch,
} = useEntitySearch({
  search: async (term) => {
    const result = await unwrap(api.GET('/clients', { params: { query: { q: term, limit: 20 } } }))
    return result.items.map(client => ({ label: client.name, value: client.id }))
  },
  debounceMs: 250,
  errorMessage: () => 'Cannot search clients right now',
})

watch(clientSearch, term => searchClients(term))

onBeforeUnmount(disposeClientSearch)

const clientId = ref<string>()
const selectedClient = ref<EntitySearchItem | null>(null)

const clientOptions = computed<EntitySearchItem[]>(() => {
  const options = [...clientItems.value]
  const id = clientId.value
  if (id && !options.some(option => option.value === id)) {
    options.unshift(selectedClient.value ?? { label: id, value: id })
  }
  return options
})

function onClientsOpen(isOpen: boolean): void {
  if (isOpen) searchClients(clientSearch.value)
}

function setClient(value: unknown): void {
  const id = typeof value === 'string' && value !== '' ? value : undefined
  clientId.value = id
  selectedClient.value = id
    ? (clientItems.value.find(option => option.value === id) ?? { label: id, value: id })
    : null
}

const extra = computed<Record<string, unknown>>(() => ({
  active: true,
  ...(clientId.value ? { client_id: clientId.value } : {}),
}))
</script>

<template>
  <div class="flex flex-col gap-4">
    <div class="max-w-md">
      <USelectMenu
        :model-value="clientId"
        v-model:search-term="clientSearch"
        :items="clientOptions"
        value-key="value"
        ignore-filter
        :loading="clientsLoading"
        placeholder="Search a client"
        aria-label="Client"
        class="w-full"
        @update:model-value="setClient"
        @update:open="onClientsOpen"
      />
      <p v-if="clientsError" class="text-error mt-1 text-xs">
        {{ clientsError }}
      </p>
    </div>

    <PlacementsReportTable
      v-if="clientId"
      :extra="extra"
      empty-text="No active placements for this client."
    />
    <UEmpty
      v-else
      icon="i-lucide-building-2"
      title="Pick a client"
      description="Choose a client to see the engineers placed there."
    />
  </div>
</template>
