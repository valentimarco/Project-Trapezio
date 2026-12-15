<script setup lang="ts">
import { useQueryCache, type EntryKey } from '@pinia/colada'
import type { Invoice } from '~/types'
import { ApiError } from '~/utils/apiError'
import { qk } from '~/utils/queryKeys'
import { useInvoiceActionError, useInvoiceWrite } from '~/composables/useInvoiceEditor'

/**
 * Add candidates to an open invoice: the client's unbilled placements
 * through the shared `PlacementPicker`, minus the ones already on the
 * invoice. `POST /invoices/{id}/placements` returns the invoice with the new
 * lines; the editor caches it and refreshes the preview, exactly like every
 * other write. A `422` field error lands under the picker; every other
 * failure is the editor's usual toast (a `wrong_state` refetches).
 */
const props = defineProps<{
  invoice: Invoice
}>()

const open = defineModel<boolean>('open', { default: false })

const { billing, unwrap } = useApi()
const queryCache = useQueryCache()
const writeInvoice = useInvoiceWrite()
const reportError = useInvoiceActionError(() => props.invoice.id)
const toast = useToast()

const selected = ref<string[]>([])
const placementError = ref('')
const saving = ref(false)

/** The placements the invoice already bills: they are not offered again. */
const excluded = computed(() => (props.invoice.charges ?? [])
  .map(charge => charge.placement_id)
  .filter((id): id is string => typeof id === 'string'))

const submitLabel = computed(() => `Add (${selected.value.length})`)

const form = computed(() => ({ placement_ids: selected.value }))

watch(open, (isOpen) => {
  if (!isOpen) return
  selected.value = []
  placementError.value = ''
})

async function submit(): Promise<void> {
  if (saving.value || selected.value.length === 0) return
  placementError.value = ''
  saving.value = true
  try {
    const updated = await unwrap(billing.POST('/invoices/{id}/placements', {
      params: { path: { id: props.invoice.id } },
      body: { placement_ids: selected.value },
    }))
    writeInvoice(updated)
    void queryCache.invalidateQueries({ key: qk.placements.all as EntryKey })
    toast.add({ title: 'Candidates added', color: 'success' })
    open.value = false
  } catch (err) {
    if (err instanceof ApiError && (err.status === 400 || err.status === 422) && err.ui.fields.placement_ids) {
      placementError.value = err.ui.fields.placement_ids
      return
    }
    reportError(err)
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <UModal
    v-model:open="open"
    title="Add candidates"
    description="Bill more of the client's unbilled placements on this invoice."
    :ui="{ footer: 'justify-end' }"
  >
    <template #body>
      <UForm :state="form" class="flex flex-col gap-4" @submit="submit">
        <UFormField label="Candidates" name="placement_ids" :error="placementError">
          <PlacementPicker
            v-model="selected"
            :client-id="invoice.client_id"
            :exclude="excluded"
          />
        </UFormField>

        <button type="submit" class="sr-only" tabindex="-1" aria-hidden="true">
          {{ submitLabel }}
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
        :label="submitLabel"
        :loading="saving"
        :disabled="saving || selected.length === 0"
        @click="submit"
      />
    </template>
  </UModal>
</template>
