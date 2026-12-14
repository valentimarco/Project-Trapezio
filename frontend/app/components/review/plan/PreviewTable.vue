<script setup lang="ts">
import type { TableColumn } from '@nuxt/ui'
import type { VNode } from 'vue'
import type { PreviewCell } from '~/types'
import { formatDate, formatMoney, formatPercent } from '~/utils/format'

/**
 * The preview grid (wireframe *Review 1*): `samples` run through the current
 * plan, one column per previewed target in order of first appearance. A cell
 * with an `issue` gets a red ring and a tooltip with the parser's message and
 * the raw text; values are shown by parser (dates DD/MM/YYYY, money and
 * percent as strings, bool Yes/No, lists joined, a full name as "First Last").
 */
const props = defineProps<{
  preview: PreviewCell[][]
  rowNumbers?: number[]
}>()

const UTooltip = resolveComponent('UTooltip')

interface PreviewRow {
  index: number
  rowNumber?: number
  cells: Record<string, PreviewCell>
}

const targets = computed(() => {
  const seen: string[] = []
  for (const row of props.preview) {
    for (const cell of row) {
      if (cell.target && !seen.includes(cell.target)) seen.push(cell.target)
    }
  }
  return seen
})

const rows = computed<PreviewRow[]>(() => props.preview.map((cells, index) => {
  const byTarget: Record<string, PreviewCell> = {}
  for (const cell of cells) {
    if (cell.target) byTarget[cell.target] = cell
  }
  return { index, rowNumber: props.rowNumbers?.[index], cells: byTarget }
}))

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
    ...targets.value.map(target => ({
      id: target,
      header: target,
      cell: ({ row }: { row: { original: PreviewRow } }) => cellContent(row.original.cells[target]),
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
