<script setup lang="ts">
import { h, resolveComponent } from 'vue'
import { useQueryCache, type EntryKey } from '@pinia/colada'
import type { DropdownMenuItem, TableColumn } from '@nuxt/ui'
import type { Invoice, InvoiceCharge } from '~/types'
import { ApiError } from '~/utils/apiError'
import { formatMoney } from '~/utils/format'
import { invoiceActions } from '~/utils/invoice'
import { qk } from '~/utils/queryKeys'
import { useInvoiceActionError, useInvoiceWrite } from '~/composables/useInvoiceEditor'

/**
 * The invoice's lines: each charge's description, the backend's own
 * calculation text, its amount (formatted, never derived), an "overridden"
 * badge and a row menu (Edit / Reset override / Remove for manual lines /
 * Remove candidate for placement lines) plus an "Add candidate" footer
 * button opening the placement picker. Every action is disabled unless
 * `editLines` is allowed, and adding candidates needs an invoice the mock
 * created (the others answer `409 mock_not_scripted`).
 */
const props = defineProps<{
  invoice: Invoice
}>()

const { billing, unwrap } = useApi()
const queryCache = useQueryCache()
const writeInvoice = useInvoiceWrite()
const reportError = useInvoiceActionError(() => props.invoice.id)
const toast = useToast()
const confirm = useConfirm()

const UBadge = resolveComponent('UBadge')
const UButton = resolveComponent('UButton')
const UDropdownMenu = resolveComponent('UDropdownMenu')

const charges = computed<InvoiceCharge[]>(() => props.invoice.charges ?? [])
const canEdit = computed(() => invoiceActions(props.invoice).editLines)

const chargeOpen = ref(false)
const editing = ref<InvoiceCharge | null>(null)
const addOpen = ref(false)

function openEdit(charge: InvoiceCharge): void {
  if (!canEdit.value) return
  editing.value = charge
  chargeOpen.value = true
}

function openAdd(): void {
  if (!canEdit.value) return
  addOpen.value = true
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

// -- remove a candidate: its placement charge goes, back to the picker -----
const removingCandidate = ref<string | null>(null)

async function removeCandidate(charge: InvoiceCharge): Promise<void> {
  const placementId = charge.placement_id
  if (!canEdit.value || !placementId || removingCandidate.value !== null) return
  const confirmed = await confirm({
    title: `Remove “${charge.description}”?`,
    description: 'The candidate goes back to the unbilled placements.',
    confirmLabel: 'Remove',
    danger: true,
  })
  if (!confirmed) return
  removingCandidate.value = placementId
  try {
    const updated = await unwrap(billing.DELETE('/invoices/{id}/placements/{placementId}', {
      params: { path: { id: props.invoice.id, placementId } },
    }))
    writeInvoice(updated)
    void queryCache.invalidateQueries({ key: qk.placements.all as EntryKey })
    toast.add({ title: 'Candidate removed', color: 'success' })
  } catch (err) {
    reportError(err)
  } finally {
    removingCandidate.value = null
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
  if (charge.placement_id) {
    // A candidate line goes back to the unbilled placements; a manual line
    // keeps its own Remove with an audit reason.
    menu.push(
      { type: 'separator' },
      {
        label: 'Remove candidate',
        icon: 'i-lucide-user-minus',
        color: 'error',
        disabled: !canEdit.value,
        onSelect: () => { void removeCandidate(charge) },
      },
    )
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
    // The card is half the page wide: let long text wrap instead of pushing the amount out.
    meta: { class: { td: 'whitespace-normal' } },
    cell: ({ row }) => row.original.description || '—',
  },
  {
    id: 'calculation',
    header: 'Calculation',
    meta: { class: { td: 'whitespace-normal' } },
    cell: ({ row }) => h('span', { class: 'text-sm text-muted' }, row.original.calculation?.text ?? '—'),
  },
  {
    id: 'amount',
    header: 'Amount',
    cell: ({ row }) => h(
      'span',
      { class: 'tabular-nums whitespace-nowrap' },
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
  addOpen.value = false
  removeOpen.value = false
  removeCharge.value = null
})
</script>

<template>
  <UCard title="Lines">
    <UTable :data="charges" :columns="columns" />

    <template #footer>
      <UButton
        icon="i-lucide-user-plus"
        label="Add candidate"
        color="neutral"
        variant="outline"
        size="sm"
        :disabled="!canEdit"
        @click="openAdd"
      />
    </template>

    <ChargeModal
      v-model:open="chargeOpen"
      :invoice-id="invoice.id"
      :charge="editing"
    />

    <AddCandidatesModal
      v-model:open="addOpen"
      :invoice="invoice"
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
