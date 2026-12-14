<script setup lang="ts">
import { h, resolveComponent } from 'vue'
import type { DropdownMenuItem, TableColumn } from '@nuxt/ui'
import type { Invoice, InvoiceCharge } from '~/types'
import { ApiError } from '~/utils/apiError'
import { formatMoney } from '~/utils/format'
import { invoiceActions } from '~/utils/invoice'
import { useInvoiceActionError, useInvoiceWrite } from '~/composables/useInvoiceEditor'

/**
 * The invoice's lines: each charge's description, the backend's own
 * calculation text, its amount (formatted, never derived), an "overridden"
 * badge and a row menu (Edit / Reset override / Remove for manual lines).
 * Add line and every menu action are disabled unless `editLines` is allowed.
 */
const props = defineProps<{
  invoice: Invoice
}>()

const { billing, unwrap } = useApi()
const writeInvoice = useInvoiceWrite()
const reportError = useInvoiceActionError(() => props.invoice.id)
const toast = useToast()

const UBadge = resolveComponent('UBadge')
const UButton = resolveComponent('UButton')
const UDropdownMenu = resolveComponent('UDropdownMenu')

const charges = computed<InvoiceCharge[]>(() => props.invoice.charges ?? [])
const canEdit = computed(() => invoiceActions(props.invoice).editLines)

const chargeOpen = ref(false)
const editing = ref<InvoiceCharge | null>(null)

function openAdd(): void {
  if (!canEdit.value) return
  editing.value = null
  chargeOpen.value = true
}

function openEdit(charge: InvoiceCharge): void {
  if (!canEdit.value) return
  editing.value = charge
  chargeOpen.value = true
}

const resettingId = ref<string | null>(null)

async function resetOverride(charge: InvoiceCharge): Promise<void> {
  if (!canEdit.value || resettingId.value) return
  resettingId.value = charge.id
  try {
    const updated = await unwrap(billing.POST('/invoices/{id}/charges/{chargeId}/reset', {
      params: { path: { id: props.invoice.id, chargeId: charge.id } },
    }))
    writeInvoice(updated)
    toast.add({ title: 'Override reset', color: 'success' })
  } catch (err) {
    reportError(err)
  } finally {
    resettingId.value = null
  }
}

// -- remove a manual line: the modal asks for the required audit reason ----
const removeOpen = ref(false)
const removeCharge = ref<InvoiceCharge | null>(null)
const removeReason = ref('')
const removeError = ref('')
const removing = ref(false)

function openRemove(charge: InvoiceCharge): void {
  if (!canEdit.value) return
  removeCharge.value = charge
  removeReason.value = ''
  removeError.value = ''
  removeOpen.value = true
}

async function confirmRemove(): Promise<void> {
  if (removing.value) return
  const charge = removeCharge.value
  if (!charge) return
  const reason = removeReason.value.trim()
  if (reason === '') {
    removeError.value = 'A reason is required'
    return
  }
  if (reason.length > 1000) {
    removeError.value = 'At most 1000 characters'
    return
  }
  removeError.value = ''
  removing.value = true
  try {
    const updated = await unwrap(billing.DELETE('/invoices/{id}/charges/{chargeId}', {
      params: {
        path: { id: props.invoice.id, chargeId: charge.id },
        query: { audit_reason: reason },
      },
    }))
    writeInvoice(updated)
    toast.add({ title: 'Line removed', color: 'success' })
    removeOpen.value = false
  } catch (err) {
    if (err instanceof ApiError) {
      if ((err.status === 400 || err.status === 422) && err.ui.fields.audit_reason) {
        removeError.value = err.ui.fields.audit_reason
      } else if (err.ui.code === 'wrong_state') {
        reportError(err)
        removeOpen.value = false
      } else {
        toast.add({ title: err.ui.message, color: 'error' })
      }
    } else {
      toast.add({ title: 'The request failed', color: 'error' })
    }
  } finally {
    removing.value = false
  }
}

function rowMenu(charge: InvoiceCharge): DropdownMenuItem[] {
  const menu: DropdownMenuItem[] = [
    {
      label: 'Edit',
      icon: 'i-lucide-pencil',
      onSelect: () => openEdit(charge),
    },
  ]
  if (charge.overridden) {
    menu.push({
      label: 'Reset override',
      icon: 'i-lucide-rotate-ccw',
      onSelect: () => { void resetOverride(charge) },
    })
  }
  if (charge.source === 'manual') {
    menu.push(
      { type: 'separator' },
      {
        label: 'Remove',
        icon: 'i-lucide-trash-2',
        color: 'error',
        onSelect: () => openRemove(charge),
      },
    )
  }
  return menu
}

const columns: TableColumn<InvoiceCharge>[] = [
  {
    accessorKey: 'description',
    header: 'Description',
    cell: ({ row }) => row.original.description || '—',
  },
  {
    id: 'calculation',
    header: 'Calculation',
    cell: ({ row }) => h('span', { class: 'text-sm text-muted' }, row.original.calculation?.text ?? '—'),
  },
  {
    id: 'amount',
    header: 'Amount',
    cell: ({ row }) => h(
      'span',
      { class: 'tabular-nums' },
      row.original.amount === null || row.original.amount === undefined ? '—' : formatMoney(row.original.amount),
    ),
  },
  {
    id: 'overridden',
    header: '',
    cell: ({ row }) => (row.original.overridden
      ? h(UBadge, { color: 'warning', variant: 'subtle', label: 'overridden' })
      : ''),
  },
  {
    id: 'actions',
    cell: ({ row }) => h(
      UDropdownMenu,
      {
        items: rowMenu(row.original),
        disabled: !canEdit.value,
        content: { align: 'end' },
      },
      () => h(UButton, {
        icon: 'i-lucide-ellipsis-vertical',
        color: 'neutral',
        variant: 'ghost',
        disabled: !canEdit.value,
        'aria-label': `Actions for ${row.original.description || 'line'}`,
        onClick: (event: Event) => event.stopPropagation(),
      }),
    ),
  },
]

watch(() => props.invoice.id, () => {
  chargeOpen.value = false
  editing.value = null
  removeOpen.value = false
  removeCharge.value = null
})
</script>

<template>
  <UCard title="Lines">
    <UTable :data="charges" :columns="columns" />

    <div class="mt-3 flex justify-end">
      <UButton
        label="Add line"
        icon="i-lucide-plus"
        :disabled="!canEdit"
        @click="openAdd"
      />
    </div>

    <ChargeModal
      v-model:open="chargeOpen"
      :invoice-id="invoice.id"
      :charge="editing"
    />

    <UModal
      v-model:open="removeOpen"
      title="Remove line"
      :description="`Remove “${removeCharge?.description ?? 'this line'}”? This manual line is removed from the invoice.`"
      :ui="{ footer: 'justify-end' }"
    >
      <template #body>
        <UFormField label="Reason" name="audit_reason" required :error="removeError">
          <UInput v-model="removeReason" maxlength="1000" :disabled="removing" class="w-full" />
        </UFormField>
      </template>
      <template #footer>
        <UButton
          color="neutral"
          variant="outline"
          label="Cancel"
          :disabled="removing"
          @click="removeOpen = false"
        />
        <UButton
          color="error"
          label="Remove"
          :loading="removing"
          :disabled="removing"
          @click="confirmRemove"
        />
      </template>
    </UModal>
  </UCard>
</template>
