<script setup lang="ts">
import { useQuery, useQueryCache, type EntryKey } from '@pinia/colada'
import type { PlacementWithNames } from '~/types'
import { useEntitySearch, type EntitySearchItem } from '~/composables/useEntitySearch'
import { ApiError } from '~/utils/apiError'
import { formatMoney, plural } from '~/utils/format'
import { qk } from '~/utils/queryKeys'

/**
 * New invoice in two steps inside one modal. Step 1 picks the client
 * (searched through `GET /clients`, the same lazy approach as the list's
 * filter) and the billing date; step 2 picks the candidates to bill (the
 * client's unbilled placements, through the shared `PlacementPicker`),
 * optionally includes the monthly subscription, and can link a candidate to
 * the client by hand through `NewPlacementModal` (the created placement is
 * refetched into the picker and preselected). `POST /invoices` creates the
 * invoice with those lines; it renders with the client's template and shows
 * on its page whatever it still needs.
 */
const open = defineModel<boolean>('open', { default: false })

const { api, billing, unwrap } = useApi()
const queryCache = useQueryCache()
const toast = useToast()

const step = ref<1 | 2>(1)
const newPlacementOpen = ref(false)
const picker = ref<{ refetch: () => Promise<unknown> } | null>(null)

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
const placementIds = ref<string[]>([])
const includeSubscription = ref(false)
const errors = ref<Record<string, string>>({})
const saving = ref(false)

/**
 * The client's subscriptions, for the optional monthly line. A failure only
 * leaves the checkbox out: the invoice is still creatable without it.
 */
const { data: subscriptions } = useQuery({
  key: () => [...qk.clients.one(clientId.value ?? ''), 'subscriptions'] as EntryKey,
  query: () => unwrap(api.GET('/subscriptions', { params: { query: { client_id: clientId.value ?? '', limit: 50 } } })),
  enabled: () => clientId.value !== undefined && clientId.value !== '',
})

const activeSubscription = computed(() =>
  (subscriptions.value?.items ?? []).find(subscription => subscription.status === 'active') ?? null,
)

/** The lines the invoice starts with: the picked candidates plus the subscription. */
const lineCount = computed(() => placementIds.value.length + (includeSubscription.value ? 1 : 0))

const submitLabel = computed(() =>
  lineCount.value > 0 ? `Create invoice (${plural(lineCount.value, 'line')})` : 'Create invoice',
)

const form = computed(() => ({
  client_id: clientId.value,
  billing_date: billingDate.value,
  placement_ids: placementIds.value,
  include_subscription: includeSubscription.value,
}))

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

/** The candidates and the subscription belong to a client: a change starts them over. */
watch(clientId, () => {
  placementIds.value = []
  includeSubscription.value = false
  newPlacementOpen.value = false
  errors.value = {}
})

/** A fresh form whenever the modal closes (the next open starts clean). */
function reset(): void {
  step.value = 1
  newPlacementOpen.value = false
  clientSearch.value = ''
  clientId.value = undefined
  selectedClient.value = null
  billingDate.value = ''
  placementIds.value = []
  includeSubscription.value = false
  errors.value = {}
  clientItems.value = []
}

watch(open, (isOpen) => {
  if (isOpen) searchClients(clientSearch.value)
  else reset()
})

function nextStep(): void {
  if (!clientId.value) {
    errors.value = { client_id: 'Choose a client' }
    return
  }
  errors.value = {}
  step.value = 2
}

function onFormSubmit(): void {
  if (step.value === 1) {
    nextStep()
    return
  }
  void submit()
}

/** A placement created by hand joins the picker and starts selected. */
function onPlacementCreated(placement: PlacementWithNames): void {
  void picker.value?.refetch()
  if (!placementIds.value.includes(placement.id)) {
    placementIds.value = [...placementIds.value, placement.id]
  }
}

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
        ...(placementIds.value.length > 0 ? { placement_ids: placementIds.value } : {}),
        ...(includeSubscription.value ? { include_subscription: true } : {}),
      },
    }))
    toast.add({ title: 'Invoice created', color: 'success' })
    void queryCache.invalidateQueries({ key: qk.invoices.all as EntryKey })
    void queryCache.invalidateQueries({ key: qk.dashboard as EntryKey })
    void queryCache.invalidateQueries({ key: qk.placements.all as EntryKey })
    open.value = false
    await navigateTo('/invoices/' + created.id)
  } catch (err) {
    if (err instanceof ApiError) {
      if (err.status === 404) {
        errors.value = { client_id: 'Client not found' }
        return
      }
      if (err.status === 400 || err.status === 422) {
        const known = new Set(['client_id', 'billing_date', 'placement_ids', 'include_subscription'])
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
    description="Creates an invoice for a client: pick the client, then the candidates to bill. It uses the client's template; anything it still needs shows up on the invoice page."
    :ui="{ footer: 'justify-end' }"
  >
    <template #body>
      <UForm :state="form" class="flex flex-col gap-4" @submit="onFormSubmit">
        <template v-if="step === 1">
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
        </template>

        <template v-else>
          <UFormField
            label="Candidates"
            name="placement_ids"
            help="Placements not yet invoiced (start date reached or unknown)"
            :error="errors.placement_ids"
          >
            <div class="flex flex-col gap-3">
              <PlacementPicker
                ref="picker"
                v-model="placementIds"
                :client-id="clientId ?? null"
              />
              <div>
                <UButton
                  color="neutral"
                  variant="outline"
                  icon="i-lucide-user-plus"
                  label="Link a candidate to this client"
                  :disabled="saving"
                  @click="newPlacementOpen = true"
                />
              </div>
            </div>
          </UFormField>

          <UFormField
            v-if="activeSubscription || errors.include_subscription"
            name="include_subscription"
            :error="errors.include_subscription"
          >
            <UCheckbox
              v-if="activeSubscription"
              v-model="includeSubscription"
              :label="`Include the monthly subscription (${formatMoney(activeSubscription?.amount)})`"
            />
          </UFormField>

          <button type="submit" class="sr-only" tabindex="-1" aria-hidden="true">
            {{ submitLabel }}
          </button>
        </template>
      </UForm>
    </template>

    <template #footer>
      <template v-if="step === 1">
        <UButton
          color="neutral"
          variant="outline"
          label="Cancel"
          :disabled="saving"
          @click="open = false"
        />
        <UButton
          label="Next"
          :disabled="!clientId"
          @click="nextStep"
        />
      </template>
      <template v-else>
        <UButton
          color="neutral"
          variant="outline"
          label="Back"
          :disabled="saving"
          @click="step = 1"
        />
        <UButton
          :label="submitLabel"
          :loading="saving"
          :disabled="saving"
          @click="submit"
        />
      </template>
    </template>
  </UModal>

  <NewPlacementModal
    v-model:open="newPlacementOpen"
    :client-id="clientId"
    @created="onPlacementCreated"
  />
</template>
