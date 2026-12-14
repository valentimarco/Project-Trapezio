<script setup lang="ts">
import { useMutation, useQueryCache, type EntryKey } from '@pinia/colada'
import { h, resolveComponent } from 'vue'
import type { DropdownMenuItem, TableColumn } from '@nuxt/ui'
import { ApiError } from '~/utils/apiError'
import { importProgress } from '~/utils/importFilters'
import { qk } from '~/utils/queryKeys'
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

const { api, unwrap } = useApi()
const queryCache = useQueryCache()
const toast = useToast()
const confirm = useConfirm()

/** Delete and Cancel-with-counters only make sense on these. */
const TERMINAL: ReadonlySet<string> = new Set(['completed', 'failed', 'cancelled'])

function open(item: ImportListItem): void {
  navigateTo(`/imports/${item.id}`)
}

/** One toast per failed mutation; a `wrong_state` also refetches what moved. */
function reportError(item: ImportListItem, error: unknown): void {
  if (error instanceof ApiError) {
    toast.add({ title: error.ui.message, color: error.ui.code === 'wrong_state' ? 'warning' : 'error' })
    if (error.ui.code === 'wrong_state') {
      queryCache.invalidateQueries({ key: qk.imports.all as EntryKey })
      queryCache.invalidateQueries({ key: qk.imports.one(item.id) as EntryKey })
    }
    return
  }
  toast.add({ title: 'The request failed', color: 'error' })
}

const cancelMutation = useMutation({
  mutation: (item: ImportListItem) =>
    unwrap(api.POST('/imports/{id}/cancel', { params: { path: { id: item.id } } })),
  onSuccess: (_data, item) => {
    toast.add({ title: `“${item.file_name}” was cancelled`, color: 'neutral' })
    queryCache.invalidateQueries({ key: qk.imports.all as EntryKey })
    queryCache.invalidateQueries({ key: qk.dashboard as EntryKey })
  },
  onError: (error, item) => reportError(item, error),
})

const deleteMutation = useMutation({
  mutation: (item: ImportListItem) =>
    unwrap(api.DELETE('/imports/{id}', { params: { path: { id: item.id } } })),
  onSuccess: (_data, item) => {
    toast.add({ title: `“${item.file_name}” was deleted`, color: 'success' })
    queryCache.invalidateQueries({ key: qk.imports.all as EntryKey })
    queryCache.invalidateQueries({ key: qk.dashboard as EntryKey })
  },
  onError: (error, item) => reportError(item, error),
})

async function remove(item: ImportListItem): Promise<void> {
  const confirmed = await confirm({
    title: `Delete “${item.file_name}”?`,
    description: 'The import\'s own tables and files are removed. The records, clients, placements and invoices it already wrote stay.',
    confirmLabel: 'Delete',
    danger: true,
  })
  if (confirmed) deleteMutation.mutate(item)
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
      onSelect: () => cancelMutation.mutate(item),
    })
  }
  if (TERMINAL.has(item.status)) {
    menu.push(
      { type: 'separator' },
      {
        label: 'Delete',
        icon: 'i-lucide-trash-2',
        color: 'error',
        onSelect: () => { void remove(item) },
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
