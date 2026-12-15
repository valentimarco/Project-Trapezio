<script setup lang="ts">
import type { Invoice } from '~/types'
import { ApiError } from '~/utils/apiError'
import { mergeNotesPoSeed, patchInput } from '~/utils/invoice'
import { useInvoiceActionError, useInvoiceWrite } from '~/composables/useInvoiceEditor'

/**
 * Notes & PO (`PATCH /invoices/{id}`): the body is built by `patchInput`
 * (only changed fields plus the required audit reason). On success the
 * returned invoice is cached and the reason is cleared; server field errors
 * land back on their fields.
 */
const props = defineProps<{
  invoice: Invoice
}>()

const { billing, unwrap } = useApi()
const writeInvoice = useInvoiceWrite()
const reportError = useInvoiceActionError(() => props.invoice.id)
const toast = useToast()

const form = reactive({ notes: '', po_number: '', audit_reason: '' })
const seeded = ref({ notes: '', po_number: '' })
const errors = ref<Record<string, string>>({})
const saving = ref(false)

function seedFrom(notes: string | null, poNumber: string | null): void {
  const next = { notes: notes ?? '', po_number: poNumber ?? '' }
  form.notes = next.notes
  form.po_number = next.po_number
  seeded.value = { ...next }
}

function mergeIncoming(): void {
  const merged = mergeNotesPoSeed(
    { notes: form.notes, po_number: form.po_number },
    seeded.value,
    { notes: props.invoice.notes, po_number: props.invoice.po_number },
  )
  form.notes = merged.values.notes
  form.po_number = merged.values.po_number
  seeded.value = merged.seeded
}

watch(() => props.invoice.id, () => {
  seedFrom(props.invoice.notes, props.invoice.po_number)
  form.audit_reason = ''
  errors.value = {}
}, { immediate: true })

watch([() => props.invoice.notes, () => props.invoice.po_number], () => {
  mergeIncoming()
})

async function save(): Promise<void> {
  if (saving.value) return
  errors.value = {}

  const result = patchInput(form, {
    notes: props.invoice.notes,
    po_number: props.invoice.po_number,
  })
  if (result.errors) {
    errors.value = result.errors
    return
  }
  if (!result.value) return

  saving.value = true
  try {
    const updated = await unwrap(billing.PATCH('/invoices/{id}', {
      params: { path: { id: props.invoice.id } },
      body: result.value,
    }))
    writeInvoice(updated)
    form.audit_reason = ''
    seedFrom(updated.notes, updated.po_number)
    toast.add({ title: 'Saved', color: 'success' })
  } catch (err) {
    if (err instanceof ApiError) {
      if ((err.status === 400 || err.status === 422) && Object.keys(err.ui.fields).length > 0) {
        const known = new Set(['notes', 'po_number', 'audit_reason'])
        const fieldErrors: Record<string, string> = {}
        let leftover = ''
        for (const [field, message] of Object.entries(err.ui.fields)) {
          if (known.has(field)) fieldErrors[field] = message
          else leftover = message
        }
        errors.value = fieldErrors
        if (leftover && !Object.keys(fieldErrors).length) toast.add({ title: err.ui.message, color: 'error' })
      } else if (err.ui.code === 'wrong_state') {
        reportError(err)
      } else {
        toast.add({ title: err.ui.message, color: 'error' })
      }
    } else {
      toast.add({ title: 'The request failed', color: 'error' })
    }
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <UCard title="Notes & PO">
    <UForm :state="form" class="flex flex-col gap-4" @submit="save">
      <UAlert
        v-if="errors._"
        color="error"
        icon="i-lucide-circle-alert"
        :description="errors._"
      />

      <UFormField label="Notes" name="notes" :error="errors.notes">
        <UTextarea v-model="form.notes" :disabled="saving" :rows="3" class="w-full" />
      </UFormField>

      <UFormField label="PO number" name="po_number" :error="errors.po_number">
        <UInput v-model="form.po_number" :disabled="saving" class="w-full" />
      </UFormField>

      <UFormField label="Reason" name="audit_reason" required :error="errors.audit_reason">
        <UInput v-model="form.audit_reason" maxlength="1000" :disabled="saving" class="w-full" />
      </UFormField>

      <div class="flex justify-end">
        <UButton type="submit" label="Save" :loading="saving" :disabled="saving" />
      </div>
    </UForm>
  </UCard>
</template>
