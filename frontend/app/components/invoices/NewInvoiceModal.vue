<script setup lang="ts">
import { useQueryCache, type EntryKey } from '@pinia/colada'
import { useEntitySearch, type EntitySearchItem } from '~/composables/useEntitySearch'
import { ApiError } from '~/utils/apiError'
import { qk } from '~/utils/queryKeys'

/**
 * New invoice: pick a client (searched through `GET /clients`, the same lazy
 * approach as the list's filter) and, optionally, the billing date.
 * `POST /invoices` creates a `manual` invoice without lines; it renders with
 * the client's template and shows on its page whatever it still needs.
 */
const open = defineModel<boolean>('open', { default: false })

const { api, billing, unwrap } = useApi()
const queryCache = useQueryCache()
const toast = useToast()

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
const billingDate = ref('')
const errors = ref<Record<string, string>>({})
const saving = ref(false)

const form = computed(() => ({ client_id: clientId.value, billing_date: billingDate.value }))

/** The options, with the selected client kept in the list when a new search does not include it. */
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

/** A fresh form whenever the modal closes (the next open starts clean). */
function reset(): void {
  clientSearch.value = ''
  clientId.value = undefined
  selectedClient.value = null
  billingDate.value = ''
  errors.value = {}
  clientItems.value = []
}

watch(open, (isOpen) => {
  if (isOpen) searchClients(clientSearch.value)
  else reset()
})

async function submit(): Promise<void> {
  if (saving.value) return
  errors.value = {}
  const client = clientId.value
  if (!client) {
    errors.value = { client_id: 'Choose a client' }
    return
  }
  saving.value = true
  try {
    const created = await unwrap(billing.POST('/invoices', {
      body: {
        client_id: client,
        ...(billingDate.value ? { billing_date: billingDate.value } : {}),
      },
    }))
    toast.add({ title: 'Invoice created', color: 'success' })
    void queryCache.invalidateQueries({ key: qk.invoices.all as EntryKey })
    void queryCache.invalidateQueries({ key: qk.dashboard as EntryKey })
    open.value = false
    await navigateTo('/invoices/' + created.id)
  } catch (err) {
    if (err instanceof ApiError) {
      if (err.status === 404) {
        errors.value = { client_id: 'Client not found' }
        return
      }
      if (err.status === 400 || err.status === 422) {
        const known = new Set(['client_id', 'billing_date'])
        const fieldErrors: Record<string, string> = {}
        let leftover = ''
        for (const [field, message] of Object.entries(err.ui.fields)) {
          if (known.has(field)) fieldErrors[field] = message
          else leftover = message
        }
        if (Object.keys(fieldErrors).length > 0) errors.value = fieldErrors
        else toast.add({ title: leftover || err.ui.message, color: 'error' })
        return
      }
      toast.add({ title: err.ui.message, color: 'error' })
      return
    }
    toast.add({ title: 'The request failed', color: 'error' })
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <UModal
    v-model:open="open"
    title="New invoice"
    description="Creates an invoice without lines for a client. It uses the client's template; anything it still needs shows up on the invoice page."
    :ui="{ footer: 'justify-end' }"
  >
    <template #body>
      <UForm :state="form" class="flex flex-col gap-4" @submit="submit">
        <UFormField label="Client" name="client_id" required :error="errors.client_id">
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
        </UFormField>

        <UFormField label="Billing date" name="billing_date" :error="errors.billing_date">
          <UInput v-model="billingDate" type="date" :disabled="saving" class="w-full" />
        </UFormField>

        <button type="submit" class="sr-only" tabindex="-1" aria-hidden="true">
          Create invoice
        </button>
      </UForm>
    </template>

    <template #footer>
      <UButton
        color="neutral"
        variant="outline"
        label="Cancel"
        :disabled="saving"
        @click="open = false"
      />
      <UButton
        label="Create invoice"
        :loading="saving"
        :disabled="saving || !clientId"
        @click="submit"
      />
    </template>
  </UModal>
</template>
