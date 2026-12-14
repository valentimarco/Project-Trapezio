<script setup lang="ts">
import type { TableColumn } from '@nuxt/ui'
import type { VNode } from 'vue'
import type { PreviewCell } from '~/types'
import { formatDate, formatMoney, formatPercent } from '~/utils/format'
import { previewColumns, previewRows, type PreviewRow } from '~/utils/plan'

/**
 * The preview grid (wireframe *Review 1*): `samples` run through the current
 * plan, one grid column per *source column* in first-appearance order — two
 * columns sharing a target (the normal case for `extra`) keep separate
 * columns instead of collapsing into one. A cell with an `issue` gets a red
 * ring and a tooltip with the parser's message and the raw text; values are
 * shown by parser (dates DD/MM/YYYY, money and percent as strings, bool
 * Yes/No, lists joined, a full name as "First Last").
 */
const props = defineProps<{
  preview: PreviewCell[][]
  rowNumbers?: number[]
}>()

const UTooltip = resolveComponent('UTooltip')

const rows = computed(() => previewRows(props.preview, props.rowNumbers))

function formatCell(cell: PreviewCell): string {
  const value = cell.value
  if (value === null || value === undefined) return '—'

  switch (cell.parser) {
    case 'date':
      return typeof value === 'string' ? formatDate(value.slice(0, 10)) : '—'
    case 'money':
      return formatMoney(typeof value === 'string' ? value : String(value))
    case 'percent':
      return formatPercent(typeof value === 'string' ? value : String(value))
    case 'bool':
      return value === true ? 'Yes' : value === false ? 'No' : '—'
    case 'full_name': {
      if (typeof value !== 'object' || value === null) return '—'
      const name = value as { first_name?: unknown, last_name?: unknown }
      const first = typeof name.first_name === 'string' ? name.first_name : ''
      const last = typeof name.last_name === 'string' ? name.last_name : ''
      return `${first} ${last}`.trim() || '—'
    }
    case 'email_list':
      return Array.isArray(value) ? value.join(', ') : String(value)
    default:
      if (Array.isArray(value)) return value.join(', ')
      if (typeof value === 'object') return JSON.stringify(value)
      return String(value)
  }
}

function cellContent(cell: PreviewCell | undefined): string | VNode {
  if (!cell) return '—'
  const text = cell.issue ? cell.raw ?? formatCell(cell) : formatCell(cell)
  if (!cell.issue) return text

  const details = [cell.issue.message, cell.raw ? `raw “${cell.raw}”` : '']
    .filter(Boolean)
    .join(' — ')
  return h(
    UTooltip,
    { text: details },
    () => h('span', { class: 'ring-1 ring-error' }, text),
  )
}

const columns = computed<TableColumn<PreviewRow>[]>(() => {
  const withRowNumbers: TableColumn<PreviewRow>[] = props.rowNumbers
    ? [{
        id: 'row',
        header: 'Row',
        cell: ({ row }) => row.original.rowNumber === undefined ? '—' : String(row.original.rowNumber),
      }]
    : []

  return [
    ...withRowNumbers,
    ...previewColumns(props.preview).map(column => ({
      id: column.key,
      header: column.label,
      cell: ({ row }: { row: { original: PreviewRow } }) => cellContent(row.original.cells[column.key]),
    })),
  ]
})
</script>

<template>
  <UTable v-if="rows.length" :data="rows" :columns="columns" />
  <p v-else class="text-muted text-sm">
    No preview rows.
  </p>
</template>
