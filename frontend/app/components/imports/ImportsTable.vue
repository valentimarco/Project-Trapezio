<script setup lang="ts">
import { h, resolveComponent } from 'vue'
import type { DropdownMenuItem, TableColumn } from '@nuxt/ui'
import { importProgress } from '~/utils/importFilters'
import type { ImportListItem } from '~/types'

/**
 * The imports list body (wireframe *Imports · list + upload*): the table
 * with the row menu, and the Cancel / Delete mutations behind it. Row
 * click opens the flow; the status badge follows the design's status →
 * color map and the progress column comes from `importProgress`.
 */
defineProps<{
  items: ImportListItem[]
}>()

const UBadge = resolveComponent('UBadge')
const UButton = resolveComponent('UButton')
const UDropdownMenu = resolveComponent('UDropdownMenu')
const UProgress = resolveComponent('UProgress')

const { cancel, remove } = useImportActions()

/** Delete and Cancel-with-counters only make sense on these. */
const TERMINAL: ReadonlySet<string> = new Set(['completed', 'failed', 'cancelled'])

function open(item: ImportListItem): void {
  navigateTo(`/imports/${item.id}`)
}

/** The row menu: Open always; Cancel unless committing or terminal; Delete on terminal imports. */
function rowMenu(row: { original: ImportListItem }): DropdownMenuItem[] {
  const item = row.original
  const menu: DropdownMenuItem[] = [
    { label: 'Open', icon: 'i-lucide-folder-open', onSelect: () => open(item) },
  ]
  if (item.status !== 'committing' && !TERMINAL.has(item.status)) {
    menu.push({
      label: 'Cancel',
      icon: 'i-lucide-ban',
      color: 'warning',
      onSelect: () => { void cancel({ id: item.id, fileName: item.file_name }) },
    })
  }
  if (TERMINAL.has(item.status)) {
    menu.push(
      { type: 'separator' },
      {
        label: 'Delete',
        icon: 'i-lucide-trash-2',
        color: 'error',
        onSelect: () => { void remove({ id: item.id, fileName: item.file_name }) },
      },
    )
  }
  return menu
}

const columns: TableColumn<ImportListItem>[] = [
  { accessorKey: 'file_name', header: 'File' },
  {
    accessorKey: 'file_size',
    header: 'Size',
    cell: ({ row }) => formatBytes(row.original.file_size),
  },
  {
    accessorKey: 'status',
    header: 'Status',
    cell: ({ row }) => h(UBadge, {
      color: statusColor('import', row.original.status),
      variant: 'subtle',
      label: row.original.status.replaceAll('_', ' '),
    }),
  },
  {
    id: 'progress',
    header: 'Progress',
    cell: ({ row }) => {
      const p = importProgress(row.original)
      if (p.value === undefined) return p.label
      return h('div', { class: 'flex items-center gap-2' }, [
        h(UProgress, { modelValue: p.value, size: 'xs', class: 'w-16' }),
        h('span', { class: 'text-muted text-xs whitespace-nowrap' }, p.label),
      ])
    },
  },
  {
    accessorKey: 'created_at',
    header: 'Started',
    cell: ({ row }) => formatDateTime(row.original.created_at),
  },
  {
    accessorKey: 'updated_at',
    header: 'Updated',
    cell: ({ row }) => formatDateTime(row.original.updated_at),
  },
  {
    id: 'actions',
    cell: ({ row }) => h(UDropdownMenu, {
      items: rowMenu(row),
      content: { align: 'end' },
      'aria-label': `Actions for ${row.original.file_name}`,
    }, () => h(UButton, {
      icon: 'i-lucide-ellipsis-vertical',
      color: 'neutral',
      variant: 'ghost',
      'aria-label': `Actions for ${row.original.file_name}`,
      onClick: (e: Event) => e.stopPropagation(),
    })),
  },
]
</script>

<template>
  <UTable
    :data="items"
    :columns="columns"
    @select="(_e, row) => open(row.original)"
  />
</template>
