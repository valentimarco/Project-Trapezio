<script setup lang="ts" generic="T">
import { h, resolveComponent, type VNode } from 'vue'
import type { TableColumn, TableRow } from '@nuxt/ui'
import { sortRows, type SortSpec } from '~/utils/tableSort'

/**
 * Shared sortable table wrapping `UTable`: header buttons with an arrow
 * indicator, loading skeleton, row click, an empty slot and a default sort.
 *
 * Sorting is client-side over the rows it is given. The list APIs have no
 * `sort` parameter, so this orders only the loaded page (50 rows per page):
 * a backend `sort` parameter would be needed for a global order.
 *
 * `UTable` owns the sorting state (`v-model:sorting` with `manualSorting`)
 * while `sortRows` supplies the comparator, so no extra dependency or
 * `@tanstack` import is needed here. A click cycles a column asc -> desc ->
 * off; off (or the initial empty state) falls back to `defaultSort`.
 */

interface TableSort {
  id: string
  desc: boolean
}

const props = withDefaults(defineProps<{
  data: T[]
  columns: TableColumn<T>[]
  loading?: boolean
  defaultSort?: SortSpec
  rowKey?: string | ((row: T) => string | number)
  /** Adds a trailing chevron column so a clickable row reads as "opens". */
  chevron?: boolean
}>(), {
  loading: false,
  chevron: false,
})

const emit = defineEmits<{
  'row-click': [row: T]
}>()

const UIcon = resolveComponent('UIcon')

const sorting = ref<TableSort[]>([])

const effectiveSort = computed<SortSpec | null>(() =>
  sorting.value[0] ?? props.defaultSort ?? null,
)

// Hand the default sort to UTable as its initial state too, so the header's
// `aria-sort` and arrow already reflect the default order on first render.
const tableSorting = computed<TableSort[]>({
  get: () => sorting.value.length > 0 ? sorting.value : (props.defaultSort ? [{ ...props.defaultSort }] : []),
  set: (value) => { sorting.value = value ?? [] },
})

const manualSorting = { manualSorting: true }

function columnId(column: TableColumn<T>): string | undefined {
  if (column.id) return column.id
  if ('accessorKey' in column && column.accessorKey !== undefined) return String(column.accessorKey)
  return undefined
}

function sortValue(row: T, id: string, index: number): unknown {
  const column = props.columns.find(entry => columnId(entry) === id) as
    | { accessorKey?: string; accessorFn?: (row: T, index: number) => unknown }
    | undefined
  if (!column) return undefined
  if (typeof column.accessorFn === 'function') return column.accessorFn(row, index)
  if (column.accessorKey !== undefined) return (row as Record<string, unknown>)[column.accessorKey]
  return (row as Record<string, unknown>)[id]
}

const sortedData = computed<T[]>(() => {
  const sort = effectiveSort.value
  if (!sort) return props.data
  return sortRows(props.data, (row, index) => sortValue(row, sort.id, index), sort)
})

function toggleSort(id: string): void {
  const current = sorting.value[0]
  if (current?.id !== id) {
    sorting.value = [{ id, desc: false }]
  } else if (!current.desc) {
    sorting.value = [{ id, desc: true }]
  } else {
    sorting.value = []
  }
}

function sortIcon(id: string, sort: SortSpec | null): string {
  if (sort?.id !== id) return 'i-lucide-chevrons-up-down'
  return sort.desc ? 'i-lucide-arrow-down' : 'i-lucide-arrow-up'
}

const chevronColumn: TableColumn<T> = {
  id: 'open',
  enableSorting: false,
  meta: { class: { th: 'w-10', td: 'w-10 text-end' } },
  cell: () => h(UIcon, { name: 'i-lucide-chevron-right', class: 'size-4 text-muted', 'aria-hidden': 'true' }),
}

const preparedColumns = computed<TableColumn<T>[]>(() => {
  const sort = effectiveSort.value
  const prepared = props.columns.map((column) => {
    const id = columnId(column)
    // Header-less columns (the row menu) are never sortable.
    if (!id || column.enableSorting === false || column.header === undefined) return column
    const original = column.header
    const header = (ctx: unknown): VNode => {
      const content = typeof original === 'function'
        ? (original as (context: unknown) => unknown)(ctx)
        : original ?? id
      const active = sort?.id === id
      return h('button', {
        type: 'button',
        class: 'group inline-flex cursor-pointer items-center gap-1 whitespace-nowrap select-none',
        'aria-label': `Sort by ${typeof original === 'string' ? original : id}`,
        onClick: (event: MouseEvent) => {
          event.stopPropagation()
          toggleSort(id)
        },
      }, [
        content as VNode | string,
        h(UIcon, {
          name: sortIcon(id, sort),
          class: `size-3.5 shrink-0 ${active ? '' : 'opacity-40 group-hover:opacity-100'}`,
          'aria-hidden': 'true',
        }),
      ])
    }
    return { ...column, enableSorting: true, header } as TableColumn<T>
  })
  return props.chevron ? [...prepared, chevronColumn] : prepared
})

const getRowId = computed(() => (row: T): string => {
  if (typeof props.rowKey === 'function') return String(props.rowKey(row))
  if (typeof props.rowKey === 'string') {
    return String((row as Record<string, unknown>)[props.rowKey])
  }
  return String((row as Record<string, unknown>).id ?? '')
})

const rowIdProp = computed(() => props.rowKey ? getRowId.value : undefined)

function onSelect(_event: Event, row: TableRow<T>): void {
  emit('row-click', row.original)
}
</script>

<template>
  <UTable
    v-model:sorting="tableSorting"
    :data="sortedData"
    :columns="preparedColumns"
    :loading="loading && data.length === 0"
    :sorting-options="manualSorting"
    :get-row-id="rowIdProp"
    :ui="{ tbody: '[&>tr[data-selectable=true]]:cursor-pointer' }"
    @select="onSelect"
  >
    <template #loading>
      <div class="flex flex-col gap-2 py-2">
        <USkeleton v-for="n in 6" :key="n" class="h-8 w-full" />
      </div>
    </template>
    <template v-if="$slots.empty" #empty>
      <slot name="empty" />
    </template>
  </UTable>
</template>
