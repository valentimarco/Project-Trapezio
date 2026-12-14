<script setup lang="ts">
import { useQueryCache, type EntryKey } from '@pinia/colada'
import type { Client } from '~/types'
import { ApiError } from '~/utils/apiError'
import { clientPutBody, rulesState } from '~/utils/entities'
import { formatDateTime } from '~/utils/format'
import { normalizeAttribute } from '~/utils/matches'
import { qk } from '~/utils/queryKeys'

/**
 * The Details tab of a client (wireframe *Client · details*).
 *
 * A PUT replaces every editable field, so the body is exactly name, fee and
 * the GET's `billing_config` untouched — never the decoration or ids. The
 * server's `FieldError[]` lands on the two form fields; a successful save
 * writes the client back into the detail cache and refreshes the list.
 */

const props = defineProps<{
  client: Client
}>()

const { api, unwrap } = useApi()
const queryCache = useQueryCache()
const toast = useToast()

const FEE_FIELD = { key: 'fee_percentage', label: 'Fee %', input: 'percent', required: true } as const

const state = reactive({ name: '', fee_percentage: '' })
const errors = ref<Record<string, string>>({})
const saving = ref(false)

function reset(client: Client): void {
  state.name = client.name
  state.fee_percentage = client.fee_percentage
  errors.value = {}
}

watch(() => props.client.id, () => reset(props.client), { immediate: true })

const rules = computed(() => {
  const status = rulesState(props.client)
  return {
    color: status === 'configured' ? 'success' as const : status === 'missing' ? 'warning' as const : 'neutral' as const,
    label: status === 'configured' ? 'configured' : status === 'missing' ? 'rules missing' : 'unknown',
  }
})

const createdByImport = computed(() => {
  const id = (props.client as Client & { created_by_import_id?: string | null }).created_by_import_id
  return id ?? null
})

/** Show the API's decimal string back once the field loses focus. */
function normalizeFee(): void {
  if (state.fee_percentage.trim() === '') return
  const normalized = normalizeAttribute(FEE_FIELD, state.fee_percentage)
  if (typeof normalized.value === 'string') {
    state.fee_percentage = normalized.value
    delete errors.value.fee_percentage
  }
}

async function save(): Promise<void> {
  if (saving.value) return
  errors.value = {}

  const name = state.name.trim()
  if (name === '') errors.value.name = 'Required'
  else if (name.length > 200) errors.value.name = 'At most 200 characters'

  const fee = normalizeAttribute(FEE_FIELD, state.fee_percentage)
  if (fee.error) errors.value.fee_percentage = fee.error
  else state.fee_percentage = String(fee.value)

  if (Object.keys(errors.value).length > 0) return

  saving.value = true
  try {
    const updated = await unwrap(api.PUT('/clients/{id}', {
      params: { path: { id: props.client.id } },
      body: clientPutBody(props.client, {
        name,
        fee_percentage: state.fee_percentage,
      }),
    }))
    // The PUT response is the undecorated client; keep the billing fields
    // the detail already had until the next decorated GET refreshes them.
    queryCache.setQueryData(qk.clients.one(props.client.id) as EntryKey, { ...props.client, ...updated } as Client)
    queryCache.invalidateQueries({ key: qk.clients.all as EntryKey })
    toast.add({ title: 'Saved', color: 'success' })
  } catch (error) {
    if (error instanceof ApiError) {
      if (Object.keys(error.ui.fields).length > 0) errors.value = { ...error.ui.fields }
      else toast.add({ title: error.ui.message, color: 'error' })
    } else {
      toast.add({ title: 'The request failed', color: 'error' })
    }
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <UForm :state="state" @submit="save">
    <div class="flex max-w-md flex-col gap-4">
      <UFormField label="Name" name="name" required :error="errors.name">
        <UInput v-model="state.name" maxlength="200" class="w-full" />
      </UFormField>

      <UFormField label="Fee %" name="fee_percentage" required :error="errors.fee_percentage">
        <UInput
          v-model="state.fee_percentage"
          inputmode="decimal"
          placeholder="15.00"
          class="w-full"
          @blur="normalizeFee"
        />
      </UFormField>

      <div class="flex flex-wrap items-center gap-x-2 gap-y-1 text-sm text-muted">
        <span>Created by</span>
        <ULink v-if="createdByImport" :to="`/imports/${createdByImport}`">
          import
        </ULink>
        <span v-else>—</span>
        <span aria-hidden="true">·</span>
        <span>updated {{ formatDateTime(client.updated_at) }}</span>
        <UBadge :color="rules.color" variant="subtle" :label="rules.label" />
      </div>

      <div class="flex justify-end">
        <UButton type="button" :loading="saving" label="Save" @click="save" />
      </div>
    </div>
  </UForm>
</template>
