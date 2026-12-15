<script setup lang="ts">
import type { Invoice, InvoiceCharge } from '~/types'
import { ApiError } from '~/utils/apiError'
import { chargeFormSeed, chargeInput } from '~/utils/invoice'
import { useInvoiceActionError, useInvoiceWrite } from '~/composables/useInvoiceEditor'

/**
 * Add or edit a line: description, amount (normalized through
 * `normalizeDecimalInput`, kept a string) and a required audit reason.
 * Add posts `POST /invoices/{id}/charges`; Edit puts
 * `PUT /invoices/{id}/charges/{chargeId}`. Every 409 (the mock's
 * `mock_not_scripted` included) is a toast with the server's message; the
 * page keeps the last invoice the backend returned.
 */
const props = defineProps<{
  invoiceId: string
  charge?: InvoiceCharge | null
}>()

const open = defineModel<boolean>('open', { default: false })
const emit = defineEmits<{ saved: [invoice: Invoice] }>()

const { billing, unwrap } = useApi()
const writeInvoice = useInvoiceWrite()
const reportError = useInvoiceActionError(() => props.invoiceId)
const toast = useToast()

const form = reactive({ description: '', amount: '', audit_reason: '' })
const errors = ref<Record<string, string>>({})
const formError = ref('')
const saving = ref(false)

function seed(): void {
  const values = chargeFormSeed(props.charge)
  form.description = values.description
  form.amount = values.amount
  form.audit_reason = values.audit_reason
  errors.value = {}
  formError.value = ''
}

watch([open, () => props.charge?.id], ([isOpen]) => {
  if (isOpen) seed()
}, { immediate: true })

const title = computed(() => (props.charge ? 'Edit line' : 'Add line'))
const description = computed(() =>
  props.charge
    ? 'Editing a computed line overrides its calculated amount.'
    : 'Add a manual line to this invoice.',
)

async function save(): Promise<void> {
  if (saving.value) return
  errors.value = {}
  formError.value = ''

  const result = chargeInput(form)
  if (result.errors) {
    errors.value = result.errors
    return
  }
  if (!result.value) return

  saving.value = true
  try {
    const updated = props.charge
      ? await unwrap(billing.PUT('/invoices/{id}/charges/{chargeId}', {
          params: { path: { id: props.invoiceId, chargeId: props.charge.id } },
          body: result.value,
        }))
      : await unwrap(billing.POST('/invoices/{id}/charges', {
          params: { path: { id: props.invoiceId } },
          body: result.value,
        }))
    writeInvoice(updated)
    toast.add({ title: props.charge ? 'Line updated' : 'Line added', color: 'success' })
    open.value = false
    emit('saved', updated)
  } catch (err) {
    if (err instanceof ApiError) {
      if (err.ui.code === 'wrong_state') {
        reportError(err)
        open.value = false
        return
      }
      if ((err.status === 400 || err.status === 422) && Object.keys(err.ui.fields).length > 0) {
        const known = new Set(['description', 'amount', 'audit_reason'])
        const fieldErrors: Record<string, string> = {}
        let leftover = ''
        for (const [field, message] of Object.entries(err.ui.fields)) {
          if (known.has(field)) fieldErrors[field] = message
          else leftover = message
        }
        if (Object.keys(fieldErrors).length > 0) errors.value = fieldErrors
        if (leftover || Object.keys(fieldErrors).length === 0) formError.value = leftover || err.ui.message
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
    :title="title"
    :description="description"
    :ui="{ footer: 'justify-end' }"
  >
    <template #body>
      <UForm :state="form" class="flex flex-col gap-4" @submit="save">
        <UAlert
          v-if="formError"
          color="error"
          icon="i-lucide-circle-alert"
          :description="formError"
        />

        <UFormField label="Description" name="description" required :error="errors.description">
          <UInput v-model="form.description" maxlength="500" :disabled="saving" class="w-full" />
        </UFormField>

        <UFormField label="Amount" name="amount" required help="e.g. 200,00" :error="errors.amount">
          <UInput v-model="form.amount" inputmode="decimal" :disabled="saving" class="w-full" />
        </UFormField>

        <UFormField label="Reason" name="audit_reason" required :error="errors.audit_reason">
          <UInput v-model="form.audit_reason" maxlength="1000" :disabled="saving" class="w-full" />
        </UFormField>

        <button type="submit" class="sr-only" tabindex="-1" aria-hidden="true">
          {{ title }}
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
        :label="charge ? 'Save line' : 'Add line'"
        :loading="saving"
        :disabled="saving"
        @click="save"
      />
    </template>
  </UModal>
</template>
