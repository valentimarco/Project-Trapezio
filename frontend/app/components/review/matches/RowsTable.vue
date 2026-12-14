<script setup lang="ts">
import { useQuery, useQueryCache, type EntryKey } from '@pinia/colada'
import type { TableColumn } from '@nuxt/ui'
import { h, resolveComponent } from 'vue'
import type { Row, RowStatus } from '~/types'
import { ApiError } from '~/utils/apiError'
import { qk } from '~/utils/queryKeys'
import { rowPatch } from '~/utils/matches'

/**
 * Review 2's missing-items stage (wireframe *Review 2*: "Rows tab · UTable
 * (expandable rows)"): the rows needing review or with errors, 50 per page,
 * each expandable into its fix form.
 *
 * Save and Skip PATCH the row and then refetch rows, matches and the import:
 * a name change can re-key a match and every counter moves. The PATCH returns
 * the re-validated row, so one that still has issues stays open with the new
 * issue list; a valid or skipped one leaves this filter on the refetch.
 */

const props = defineProps<{
  importId: string
}>()

const PAGE_SIZE = 50

const ROW_COLORS: Record<RowStatus, 'warning' | 'error' | 'success' | 'neutral'> = {
  needs_review: 'warning',
  error: 'error',
  valid: 'success',
  skipped: 'neutral',
}

const { api, unwrap } = useApi()
const queryCache = useQueryCache()
const onActionError = useActionError(() => props.importId)

const statusValue = ref('needs_review')
const status = computed({
  get: () => statusValue.value,
  set: (value: string | number) => { statusValue.value = String(value) },
})
const page = ref(1)

interface RowPage {
  items: Row[]
  total: number
}

const { data, error, isPending } = useQuery<RowPage, ApiError>({
  key: () => [...qk.imports.rows(props.importId), status.value, page.value],
  query: () => unwrap(api.GET('/imports/{id}/rows', {
    params: {
      path: { id: props.importId },
      query: {
        status: status.value as RowStatus,
        limit: PAGE_SIZE,
        offset: (page.value - 1) * PAGE_SIZE,
      },
    },
  })),
})

const statusItems = [
  { label: 'Needs review', value: 'needs_review' },
  { label: 'Errors', value: 'error' },
]

watch(status, () => {
  page.value = 1
})

function rowKey(row: Row): string {
  return `${row.import_sheet_id}:${row.row_number}`
}

const expanded = ref<Record<string, boolean>>({})
const overrides = ref<Record<string, Row>>({})
const pendingKey = ref<string | null>(null)

const rows = computed(() => (data.value?.items ?? []).map(row => overrides.value[rowKey(row)] ?? row))
const total = computed(() => data.value?.total ?? 0)

// The refetched page is the truth again; the override only bridged the gap.
watch(data, () => {
  overrides.value = {}
})

async function save(row: Row, values: Record<string, string>, skip = false): Promise<void> {
  const key = rowKey(row)
  pendingKey.value = key
  try {
    const updated = await unwrap(api.PATCH('/imports/{id}/sheets/{sheetId}/rows/{row}', {
      params: {
        path: {
          id: props.importId,
          sheetId: row.import_sheet_id,
          row: row.row_number,
        },
      },
      body: rowPatch(values, skip),
    }))

    queryCache.invalidateQueries({ key: qk.imports.rows(props.importId) as EntryKey })
    queryCache.invalidateQueries({ key: qk.imports.matches(props.importId) as EntryKey })
    queryCache.invalidateQueries({ key: qk.imports.one(props.importId) as EntryKey })

    if (updated.issues.length) {
      overrides.value = { ...overrides.value, [key]: updated }
      expanded.value = { ...expanded.value, [key]: true }
    } else {
      const next = { ...expanded.value }
      delete next[key]
      expanded.value = next
      const cleanOverrides = { ...overrides.value }
      delete cleanOverrides[key]
      overrides.value = cleanOverrides
    }
  } catch (e) {
    onActionError(e)
  } finally {
    pendingKey.value = null
  }
}

function retry(): void {
  queryCache.invalidateQueries({ key: qk.imports.rows(props.importId) as EntryKey })
}

const UButton = resolveComponent('UButton')
const UBadge = resolveComponent('UBadge')

const columns: TableColumn<Row>[] = [
  {
    id: 'expand',
    cell: ({ row }) => h(UButton, {
      color: 'neutral',
      variant: 'ghost',
      square: true,
      icon: 'i-lucide-chevron-down',
      'aria-label': 'Expand row',
      'ui': {
        leadingIcon: ['transition-transform', row.getIsExpanded() ? 'duration-200 rotate-180' : ''],
      },
      'onClick': () => row.toggleExpanded(),
    }),
  },
  { accessorKey: 'sheet_name', header: 'Sheet' },
  { accessorKey: 'row_number', header: 'Row' },
  {
    id: 'status',
    header: 'Status',
    cell: ({ row }) => h(UBadge, {
      color: ROW_COLORS[row.original.status] ?? 'neutral',
      variant: 'subtle',
      label: row.original.status.replaceAll('_', ' '),
    }),
  },
  {
    id: 'issue',
    header: 'Issues',
    cell: ({ row }) => row.original.issues[0]?.message ?? '—',
  },
]
</script>

<template>
  <div class="space-y-4">
    <div class="flex flex-wrap items-center gap-3">
      <UToggleGroup v-model="status" :items="statusItems" />
      <UPagination
        v-if="total > PAGE_SIZE"
        v-model:page="page"
        :total="total"
        :items-per-page="PAGE_SIZE"
        :sibling-count="1"
        show-edges
        class="ms-auto"
      />
    </div>

    <template v-if="isPending && !data">
      <USkeleton class="h-10 w-full" />
      <USkeleton class="h-16 w-full" />
    </template>

    <UAlert
      v-else-if="error"
      color="error"
      icon="i-lucide-circle-alert"
      title="Cannot load the rows"
      :description="error.ui.message"
    >
      <template #actions>
        <UButton
          color="neutral"
          variant="outline"
          size="xs"
          icon="i-lucide-refresh-cw"
          label="Retry"
          @click="retry()"
        />
      </template>
    </UAlert>

    <UEmpty
      v-else-if="!rows.length"
      icon="i-lucide-list-checks"
      title="No rows here"
      :description="status === 'error' ? 'No row has an error.' : 'No row needs review.'"
    />

    <UTable
      v-else
      v-model:expanded="expanded"
      :data="rows"
      :columns="columns"
      :get-row-id="row => rowKey(row)"
    >
      <template #expanded="{ row }">
        <RowFixForm
          :row="row.original"
          :pending="pendingKey === rowKey(row.original)"
          @save="values => save(row.original, values)"
          @skip="save(row.original, {}, true)"
        />
      </template>
    </UTable>
  </div>
</template>
