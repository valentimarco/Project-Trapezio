<script setup lang="ts">
import { useQuery, useQueryCache, type EntryKey } from '@pinia/colada'
import type { PlacementCreateInput, PlacementWithNames } from '~/types'
import { useEntitySearch, type EntitySearchItem } from '~/composables/useEntitySearch'
import { ApiError } from '~/utils/apiError'
import { normalizeDecimalInput } from '~/utils/format'
import { validatePlacementForm } from '~/utils/placement'
import { qk } from '~/utils/queryKeys'

/**
 * Create a placement by hand, for special cases only: placements normally
 * come from imports. Step 0 is a warning the user must acknowledge every
 * time the modal opens; step 1 is the form (client and candidate searchable,
 * a required role, account manager, dates, RAL greater than 0 and an
 * optional fee percentage defaulting to the client's). A client or candidate
 * passed by the caller is shown read-only (its name is loaded when only the
 * id is known).
 *
 * `POST /placements` is the billing contract's endpoint: a 409 means the
 * candidate already has that role at this client (shown under Role); field
 * errors land under their fields. On success the placements and
 * relationship trees are invalidated and the new placement is emitted.
 */
const props = defineProps<{
  clientId?: string
  candidateId?: string
}>()

const open = defineModel<boolean>('open', { default: false })
const emit = defineEmits<{ created: [placement: PlacementWithNames] }>()

const { api, billing, unwrap } = useApi()
const queryCache = useQueryCache()
const toast = useToast()

const step = ref<0 | 1>(0)
const saving = ref(false)
const errors = ref<Record<string, string>>({})

const form = reactive({
  client_id: props.clientId ?? '',
  candidate_id: props.candidateId ?? '',
  account_manager_id: '',
  role: '',
  signed_at: '',
  start_date: '',
  end_date: '',
  ral: '',
  fee_percentage: '',
})

const fixedClientName = ref('')
const fixedCandidateName = ref('')

const fixedClientLabel = computed(() =>
  fixedClientName.value || (props.clientId ? props.clientId.slice(0, 8) : ''),
)
const fixedCandidateLabel = computed(() =>
  fixedCandidateName.value || (props.candidateId ? props.candidateId.slice(0, 8) : ''),
)

async function loadFixedNames(): Promise<void> {
  if (props.clientId) {
    try {
      const client = await unwrap(api.GET('/clients/{id}', { params: { path: { id: props.clientId } } }))
      fixedClientName.value = client.name
    } catch {
      fixedClientName.value = ''
    }
  }
  if (props.candidateId) {
    try {
      const candidate = await unwrap(api.GET('/candidates/{id}', { params: { path: { id: props.candidateId } } }))
      fixedCandidateName.value = [candidate.first_name, candidate.last_name]
        .filter(part => part.trim() !== '')
        .join(' ')
    } catch {
      fixedCandidateName.value = ''
    }
  }
}

// -- client and candidate searches (same lazy pattern as New invoice) -------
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

watch(clientSearch, (term) => {
  if (!props.clientId) searchClients(term)
})

const candidateSearch = ref('')
const {
  items: candidateItems,
  error: candidatesError,
  loading: candidatesLoading,
  onSearch: searchCandidates,
  dispose: disposeCandidateSearch,
} = useEntitySearch({
  search: async (term) => {
    const result = await unwrap(api.GET('/candidates', { params: { query: { q: term, limit: 20 } } }))
    return result.items.map((candidate) => {
      const name = [candidate.first_name, candidate.last_name]
        .filter(part => part.trim() !== '')
        .join(' ')
      return { label: name !== '' ? name : candidate.id, value: candidate.id }
    })
  },
  debounceMs: 250,
  errorMessage: () => 'Cannot search candidates right now',
})

watch(candidateSearch, (term) => {
  if (!props.candidateId) searchCandidates(term)
})

onBeforeUnmount(() => {
  disposeClientSearch()
  disposeCandidateSearch()
})

const selectedClient = ref<EntitySearchItem | null>(null)
const selectedCandidate = ref<EntitySearchItem | null>(null)

/** The options, with the selected client kept in the list when a new search does not include it. */
const clientOptions = computed<EntitySearchItem[]>(() => {
  const options = [...clientItems.value]
  const id = form.client_id
  if (id && !options.some(option => option.value === id)) {
    options.unshift(selectedClient.value ?? { label: id, value: id })
  }
  return options
})

/** The options, with the selected candidate kept in the list when a new search does not include it. */
const candidateOptions = computed<EntitySearchItem[]>(() => {
  const options = [...candidateItems.value]
  const id = form.candidate_id
  if (id && !options.some(option => option.value === id)) {
    options.unshift(selectedCandidate.value ?? { label: id, value: id })
  }
  return options
})

function onClientsOpen(isOpen: boolean): void {
  if (isOpen) searchClients(clientSearch.value)
}

function onCandidatesOpen(isOpen: boolean): void {
  if (isOpen) searchCandidates(candidateSearch.value)
}

function setClient(value: unknown): void {
  const id = typeof value === 'string' && value !== '' ? value : ''
  form.client_id = id
  selectedClient.value = id
    ? (clientItems.value.find(option => option.value === id) ?? { label: id, value: id })
    : null
}

function setCandidate(value: unknown): void {
  const id = typeof value === 'string' && value !== '' ? value : ''
  form.candidate_id = id
  selectedCandidate.value = id
    ? (candidateItems.value.find(option => option.value === id) ?? { label: id, value: id })
    : null
}

// -- account managers (loaded once through the query cache) ----------------
const {
  data: accountManagers,
  error: accountManagersError,
  isLoading: accountManagersLoading,
} = useQuery<{ items: { id: string; name: string }[]; total: number }, ApiError>({
  key: ['account-managers', 'options'] as EntryKey,
  query: () => unwrap(api.GET('/account-managers', { params: { query: { limit: 200 } } })),
  enabled: () => open.value,
})

const accountManagerItems = computed<EntitySearchItem[]>(() =>
  (accountManagers.value?.items ?? []).map(manager => ({ label: manager.name, value: manager.id })),
)

function setAccountManager(value: unknown): void {
  form.account_manager_id = typeof value === 'string' ? value : ''
}

function reset(): void {
  step.value = 0
  form.client_id = props.clientId ?? ''
  form.candidate_id = props.candidateId ?? ''
  form.account_manager_id = ''
  form.role = ''
  form.signed_at = ''
  form.start_date = ''
  form.end_date = ''
  form.ral = ''
  form.fee_percentage = ''
  errors.value = {}
  clientSearch.value = ''
  candidateSearch.value = ''
  clientItems.value = []
  candidateItems.value = []
  selectedClient.value = null
  selectedCandidate.value = null
  fixedClientName.value = ''
  fixedCandidateName.value = ''
}

watch(open, (isOpen) => {
  if (!isOpen) {
    reset()
    return
  }
  reset()
  if (props.clientId || props.candidateId) void loadFixedNames()
  if (!props.clientId) searchClients('')
  if (!props.candidateId) searchCandidates('')
})

async function submit(): Promise<void> {
  if (saving.value) return
  errors.value = {}
  const validation = validatePlacementForm(form)
  if (Object.keys(validation).length > 0) {
    errors.value = validation
    return
  }
  const ral = normalizeDecimalInput(form.ral)
  if (ral === null) {
    errors.value = { ral: 'Not a valid amount' }
    return
  }
  const fee = form.fee_percentage.trim() !== '' ? normalizeDecimalInput(form.fee_percentage) : null
  if (form.fee_percentage.trim() !== '' && fee === null) {
    errors.value = { fee_percentage: 'Not a valid percentage' }
    return
  }
  const signedAt = form.signed_at.trim()
  const startDate = form.start_date.trim()
  const endDate = form.end_date.trim()
  const body: PlacementCreateInput = {
    client_id: form.client_id.trim(),
    candidate_id: form.candidate_id.trim(),
    account_manager_id: form.account_manager_id.trim(),
    role: form.role.trim(),
    signed_at: signedAt,
    ral,
    ...(startDate !== '' ? { start_date: startDate } : {}),
    ...(endDate !== '' ? { end_date: endDate } : {}),
    ...(fee !== null ? { fee_percentage: fee } : {}),
  }
  saving.value = true
  try {
    const created = await unwrap(billing.POST('/placements', { body }))
    toast.add({ title: 'Placement created', color: 'success' })
    void queryCache.invalidateQueries({ key: qk.placements.all as EntryKey })
    void queryCache.invalidateQueries({ key: qk.relationships.all as EntryKey })
    emit('created', created)
    open.value = false
  } catch (err) {
    if (err instanceof ApiError) {
      if (err.status === 409) {
        errors.value = { role: 'This candidate already has this role at this client' }
        return
      }
      if (err.status === 400 || err.status === 422) {
        const known = new Set([
          'client_id',
          'candidate_id',
          'account_manager_id',
          'role',
          'signed_at',
          'start_date',
          'end_date',
          'ral',
          'fee_percentage',
        ])
        const fieldErrors: Record<string, string> = {}
        let leftover = ''
        for (const [field, message] of Object.entries(err.ui.fields)) {
          if (known.has(field)) fieldErrors[field] = message
          else leftover = message
        }
        if (Object.keys(fieldErrors).length > 0) {
          errors.value = fieldErrors
          if (leftover) toast.add({ title: leftover, color: 'error' })
        } else {
          toast.add({ title: leftover || err.ui.message, color: 'error' })
        }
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
    title="New placement"
    description="Create a placement by hand for a special case."
    :ui="{ footer: 'justify-end' }"
  >
    <template #body>
      <div v-if="step === 0" class="flex flex-col gap-4">
        <UAlert
          color="warning"
          icon="i-lucide-circle-alert"
          title="Use this only in special cases"
          description="Placements normally come from imports and are what invoices are calculated from. Create one by hand only when something is missing from the files. Each candidate needs a different role per client, and the RAL must be greater than 0."
        />
      </div>

      <UForm v-else :state="form" class="flex flex-col gap-4" @submit="submit">
        <UFormField label="Client" name="client_id" required :error="errors.client_id">
          <p v-if="clientId" class="text-sm">
            {{ fixedClientLabel }}
          </p>
          <USelectMenu
            v-else
            :model-value="form.client_id || undefined"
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
          <p v-if="!clientId && clientsError" class="text-error mt-1 text-xs">
            {{ clientsError }}
          </p>
        </UFormField>

        <UFormField label="Candidate" name="candidate_id" required :error="errors.candidate_id">
          <p v-if="candidateId" class="text-sm">
            {{ fixedCandidateLabel }}
          </p>
          <USelectMenu
            v-else
            :model-value="form.candidate_id || undefined"
            v-model:search-term="candidateSearch"
            :items="candidateOptions"
            value-key="value"
            ignore-filter
            :loading="candidatesLoading"
            placeholder="Search a candidate"
            aria-label="Candidate"
            class="w-full"
            @update:model-value="setCandidate"
            @update:open="onCandidatesOpen"
          />
          <p v-if="!candidateId && candidatesError" class="text-error mt-1 text-xs">
            {{ candidatesError }}
          </p>
        </UFormField>

        <UFormField label="Role" name="role" required :error="errors.role">
          <UInput v-model="form.role" maxlength="200" :disabled="saving" class="w-full" />
        </UFormField>

        <UFormField
          label="Account manager"
          name="account_manager_id"
          required
          :error="errors.account_manager_id"
        >
          <USelectMenu
            :model-value="form.account_manager_id || undefined"
            :items="accountManagerItems"
            value-key="value"
            :loading="accountManagersLoading"
            :disabled="saving"
            placeholder="Choose an account manager"
            aria-label="Account manager"
            class="w-full"
            @update:model-value="setAccountManager"
          />
          <p v-if="accountManagersError" class="text-error mt-1 text-xs">
            {{ accountManagersError.ui.message }}
          </p>
        </UFormField>

        <UFormField label="Signed on" name="signed_at" required :error="errors.signed_at">
          <UInput v-model="form.signed_at" type="date" :disabled="saving" class="w-full" />
        </UFormField>

        <UFormField label="Start date" name="start_date" :error="errors.start_date">
          <UInput v-model="form.start_date" type="date" :disabled="saving" class="w-full" />
        </UFormField>

        <UFormField label="End date" name="end_date" :error="errors.end_date">
          <UInput v-model="form.end_date" type="date" :disabled="saving" class="w-full" />
        </UFormField>

        <UFormField label="RAL" name="ral" required help="e.g. 35000,00" :error="errors.ral">
          <UInput v-model="form.ral" inputmode="decimal" :disabled="saving" class="w-full" />
        </UFormField>

        <UFormField label="Fee %" name="fee_percentage" :error="errors.fee_percentage">
          <UInput
            v-model="form.fee_percentage"
            inputmode="decimal"
            placeholder="Client's default"
            :disabled="saving"
            class="w-full"
          />
        </UFormField>

        <button type="submit" class="sr-only" tabindex="-1" aria-hidden="true">
          Create placement
        </button>
      </UForm>
    </template>

    <template #footer>
      <template v-if="step === 0">
        <UButton
          color="neutral"
          variant="outline"
          label="Cancel"
          @click="open = false"
        />
        <UButton
          label="I understand, continue"
          @click="step = 1"
        />
      </template>
      <template v-else>
        <UButton
          color="neutral"
          variant="outline"
          label="Back"
          :disabled="saving"
          @click="step = 0"
        />
        <UButton
          color="neutral"
          variant="outline"
          label="Cancel"
          :disabled="saving"
          @click="open = false"
        />
        <UButton
          label="Create placement"
          :loading="saving"
          :disabled="saving"
          @click="submit"
        />
      </template>
    </template>
  </UModal>
</template>
