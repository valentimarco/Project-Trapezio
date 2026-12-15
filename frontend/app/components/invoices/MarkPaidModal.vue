<script setup lang="ts">
import { CalendarDate } from '@internationalized/date'
import { shallowRef } from 'vue'
import type { Invoice } from '~/types'
import { ApiError } from '~/utils/apiError'
import { fromIsoDate, toIsoDate } from '~/utils/entities'
import { useInvoiceActionError, useInvoiceWrite } from '~/composables/useInvoiceEditor'

/**
 * Mark paid: a `UInputDate` defaulting to today in Europe/Rome (a UI default
 * computed once via `Intl`, not a billing calculation) and `POST /mark-paid`
 * with the ISO date. The returned invoice replaces the cache on success.
 */
const props = defineProps<{
  invoiceId: string
}>()

const open = defineModel<boolean>('open', { default: false })
const emit = defineEmits<{ saved: [invoice: Invoice] }>()

const { billing, unwrap } = useApi()
const writeInvoice = useInvoiceWrite()
const reportError = useInvoiceActionError(() => props.invoiceId)
const toast = useToast()

/** Today's calendar date in Europe/Rome as `YYYY-MM-DD`, computed once. */
const todayIso = (() => {
  const parts = new Intl.DateTimeFormat('en-US', {
    timeZone: 'Europe/Rome',
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
  }).formatToParts(new Date())
  const get = (type: Intl.DateTimeFormatPartTypes): string =>
    parts.find(part => part.type === type)?.value ?? ''
  return `${get('year')}-${get('month')}-${get('day')}`
})()

const paidDate = shallowRef<CalendarDate | null>(fromIsoDate(todayIso))
const error = ref('')
const saving = ref(false)

watch(open, (isOpen) => {
  if (!isOpen) return
  paidDate.value = fromIsoDate(todayIso)
  error.value = ''
})

async function submit(): Promise<void> {
  if (saving.value) return
  const iso = toIsoDate(paidDate.value)
  if (!iso) {
    error.value = 'Choose a date'
    return
  }
  error.value = ''
  saving.value = true
  try {
    const updated = await unwrap(billing.POST('/invoices/{id}/mark-paid', {
      params: { path: { id: props.invoiceId } },
      body: { paid_at: iso },
    }))
    writeInvoice(updated)
    toast.add({ title: 'Invoice marked paid', color: 'success' })
    open.value = false
    emit('saved', updated)
  } catch (err) {
    if (err instanceof ApiError && (err.status === 400 || err.status === 422) && err.ui.fields.paid_at) {
      error.value = err.ui.fields.paid_at
    } else if (err instanceof ApiError && (err.status === 400 || err.status === 422)) {
      error.value = err.ui.message
    } else {
      reportError(err)
      if (err instanceof ApiError && err.ui.code === 'wrong_state') open.value = false
    }
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <UModal
    v-model:open="open"
    title="Mark paid"
    description="Choose the date the invoice was paid."
    :ui="{ footer: 'justify-end' }"
  >
    <template #body>
      <UForm :state="{ paid_at: todayIso }" class="flex flex-col gap-4" @submit="submit">
        <UFormField label="Paid on" name="paid_at" required :error="error">
          <UInputDate v-model="paidDate" class="w-full" />
        </UFormField>
        <button type="submit" class="sr-only" tabindex="-1" aria-hidden="true">
          Mark paid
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
        label="Mark paid"
        :loading="saving"
        :disabled="saving"
        @click="submit"
      />
    </template>
  </UModal>
</template>
