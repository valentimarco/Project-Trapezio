<script setup lang="ts">
import { h, resolveComponent } from 'vue'
import type { TableColumn } from '@nuxt/ui'
import type { Invoice, InvoiceStatus } from '~/types'
import { formatDate, formatMoney } from '~/utils/format'
import { statusColor } from '~/utils/statusColor'

/**
 * The invoice list table (wireframe *Invoices · list*). Every value is the
 * backend's: money and dates are formatted, never derived. Rows link to the
 * editor; a row click and Enter on the client link both open `/invoices/{id}`.
 * Built on `DataTable`, so every column sorts client-side over the loaded
 * page (the API has no `sort` parameter).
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

/** The numeric value behind a money string, used only for sorting. */
function totalSortValue(invoice: Invoice): number | null {
  const value = Number(invoice.total)
  return Number.isFinite(value) ? value : null
}

function open(invoice: Invoice): void {
  void navigateTo(`/invoices/${invoice.id}`)
}

const columns: TableColumn<Invoice>[] = [
  {
    accessorKey: 'client_name',
    header: 'Client',
    cell: ({ row }) => {
      const link = h(ULink, { to: `/invoices/${row.original.id}`, class: 'font-medium' }, () =>
        row.original.client_name ?? '—')
      const missing = row.original.missing ?? []
      if (missing.length === 0) return link
      // Something is missing: flag the row next to the name, the details in the tooltip.
      const text = `Missing: ${missing.map(item => item.label).join(', ')}`
      return h('span', { class: 'inline-flex items-center gap-2' }, [
        h(UTooltip, { text }, () => h(UIcon, { name: 'i-lucide-triangle-alert', class: 'size-4 text-warning' })),
        link,
      ])
    },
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
    accessorFn: invoice => invoice.billing_date ?? invoice.period_start ?? null,
    header: 'Billing date',
    cell: ({ row }) => billingDate(row.original),
  },
  {
    id: 'total',
    accessorFn: totalSortValue,
    header: 'Total',
    cell: ({ row }) => totalCell(row.original),
  },
  {
    id: 'due_date',
    accessorFn: invoice => invoice.due_date ?? null,
    header: 'Due',
    cell: ({ row }) => formatDate(row.original.due_date),
  },
  {
    id: 'missing',
    accessorFn: invoice => invoice.missing?.length ?? 0,
    header: 'Missing',
    cell: ({ row }) => missingCell(row.original),
  },
  {
    id: 'delivery',
    accessorFn: invoice => invoice.delivery?.status ?? null,
    header: 'Delivery',
    cell: ({ row }) => deliveryCell(row.original),
  },
  {
    id: 'status',
    accessorFn: invoice => invoice.status ?? null,
    header: 'Status',
    cell: ({ row }) => statusCell(row.original),
  },
]
</script>

<template>
  <DataTable
    :data="items"
    :columns="columns"
    :loading="loading"
    row-key="id"
    chevron
    @row-click="open"
  />
</template>
