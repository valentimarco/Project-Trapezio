<script setup lang="ts">
import { h, resolveComponent } from 'vue'
import type { TableColumn, TableRow } from '@nuxt/ui'
import type { Invoice, InvoiceStatus } from '~/types'
import { formatDate, formatMoney } from '~/utils/format'
import { statusColor } from '~/utils/statusColor'

/**
 * The invoice list table (wireframe *Invoices · list*). Every value is the
 * backend's: money and dates are formatted, never derived. Rows link to the
 * editor; a row click and Enter on the client link both open `/invoices/{id}`.
 *
 * Fields the real backend may omit in its old shape (`missing`, `delivery`,
 * `overdue`) degrade to `—` instead of crashing.
 */

defineProps<{
  items: Invoice[]
  loading?: boolean
}>()

const UBadge = resolveComponent('UBadge')
const ULink = resolveComponent('ULink')
const UTooltip = resolveComponent('UTooltip')
const UIcon = resolveComponent('UIcon')

const INVOICE_STATUS_LABEL: Record<InvoiceStatus, string> = {
  blocked: 'blocked',
  ready_for_review: 'ready',
  issued: 'issued',
  paid: 'paid',
}

const DELIVERY_LABEL: Record<string, string> = {
  not_sent: 'not sent',
  queued: 'queued',
  sent: 'sent',
  failed: 'failed',
}

/** The billing date, else the service period the backend gave, else a dash. */
function billingDate(invoice: Invoice): string {
  if (invoice.billing_date) return formatDate(invoice.billing_date)
  if (invoice.period_start && invoice.period_end) {
    return `${formatDate(invoice.period_start)} – ${formatDate(invoice.period_end)}`
  }
  return '—'
}

function totalCell(invoice: Invoice) {
  const amount = h('span', { class: 'tabular-nums' }, formatMoney(invoice.total))
  if (invoice.status !== 'blocked') return amount
  return h('span', { class: 'inline-flex items-center gap-1' }, [
    amount,
    h(UTooltip, { text: 'Total counts only the amounts that are known so far' }, () =>
      h(UIcon, { name: 'i-lucide-info', class: 'size-4 text-muted' })),
  ])
}

function missingCell(invoice: Invoice) {
  const count = invoice.missing?.length ?? 0
  if (count > 0) return h(UBadge, { color: 'warning', variant: 'subtle', label: String(count) })
  return h('span', { class: 'text-muted' }, '0')
}

function deliveryCell(invoice: Invoice) {
  const delivery = invoice.delivery
  if (!delivery || !delivery.status) return '—'
  const badge = h(UBadge, {
    color: statusColor('delivery', delivery.status),
    variant: 'subtle',
    label: DELIVERY_LABEL[delivery.status] ?? delivery.status,
  })
  if (delivery.status === 'failed' && delivery.error) {
    return h(UTooltip, { text: delivery.error }, () => badge)
  }
  return badge
}

function statusCell(invoice: Invoice) {
  if (!invoice.status) return '—'
  const badge = h(UBadge, {
    color: statusColor('invoice', invoice.status),
    variant: 'subtle',
    label: INVOICE_STATUS_LABEL[invoice.status] ?? invoice.status,
  })
  if (invoice.overdue !== true) return badge
  return h('div', { class: 'flex items-center gap-2' }, [
    badge,
    h(UBadge, { color: 'error', variant: 'subtle', label: 'overdue' }),
  ])
}

function open(invoice: Invoice): void {
  void navigateTo(`/invoices/${invoice.id}`)
}

function onSelect(_event: Event, row: TableRow<Invoice>): void {
  open(row.original)
}

const columns: TableColumn<Invoice>[] = [
  {
    accessorKey: 'client_name',
    header: 'Client',
    cell: ({ row }) => h(ULink, { to: `/invoices/${row.original.id}`, class: 'font-medium' }, () =>
      row.original.client_name ?? '—'),
  },
  {
    accessorKey: 'kind',
    header: 'Kind',
    cell: ({ row }) => (row.original.kind
      ? h(UBadge, { color: 'neutral', variant: 'subtle', label: row.original.kind })
      : '—'),
  },
  {
    id: 'billing_date',
    header: 'Billing date',
    cell: ({ row }) => billingDate(row.original),
  },
  {
    id: 'total',
    header: 'Total',
    cell: ({ row }) => totalCell(row.original),
  },
  {
    id: 'due_date',
    header: 'Due',
    cell: ({ row }) => formatDate(row.original.due_date),
  },
  {
    id: 'missing',
    header: 'Missing',
    cell: ({ row }) => missingCell(row.original),
  },
  {
    id: 'delivery',
    header: 'Delivery',
    cell: ({ row }) => deliveryCell(row.original),
  },
  {
    id: 'status',
    header: 'Status',
    cell: ({ row }) => statusCell(row.original),
  },
]
</script>

<template>
  <UTable
    :data="items"
    :columns="columns"
    :loading="loading && items.length === 0"
    @select="onSelect"
  >
    <template #loading>
      <div class="flex flex-col gap-2 py-2">
        <USkeleton v-for="n in 6" :key="n" class="h-8 w-full" />
      </div>
    </template>
  </UTable>
</template>
