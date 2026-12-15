<script setup lang="ts">
import { useQueryCache, type EntryKey } from '@pinia/colada'
import { h, resolveComponent } from 'vue'
import type { DropdownMenuItem, TableColumn } from '@nuxt/ui'
import type { InvoiceTemplate } from '~/types'
import { ApiError } from '~/utils/apiError'
import { formatDateTime } from '~/utils/format'
import { deleteWithConfirm } from '~/utils/inUse'
import { qk } from '~/utils/queryKeys'
import { useEntityList } from '~/composables/useEntityList'

/**
 * Templates (wireframe *Templates · list*): the only entity the user
 * creates. New opens an empty template in the editor; Make default replaces
 * the current default (the contract has no "unset default"); Delete confirms
 * first and turns a `409 in_use` into its explanation.
 */
const PAGE_SIZE = 50

const { billing, unwrap } = useApi()
const queryCache = useQueryCache()
const toast = useToast()
const confirm = useConfirm()

const UBadge = resolveComponent('UBadge')
const ULink = resolveComponent('ULink')

const list = useEntityList<InvoiceTemplate>(
  qk.templates.all,
  params => unwrap(billing.GET('/invoice-templates', { params: { query: params as never } })),
)
const { page, items, total, isLoading, error, refetch } = list

const creating = ref(false)

function invalidateTemplates(): void {
  queryCache.invalidateQueries({ key: qk.templates.all as EntryKey })
  queryCache.invalidateQueries({ key: qk.clients.all as EntryKey })
}

async function createTemplate(): Promise<void> {
  if (creating.value) return
  creating.value = true
  try {
    const created = await unwrap(billing.POST('/invoice-templates', {
      body: { name: 'Untitled template', body_html: '<p></p>', fields: [] },
    }))
    invalidateTemplates()
    await navigateTo(`/templates/${created.id}`)
  } catch (err) {
    toast.add({
      title: err instanceof ApiError ? err.ui.message : 'The request failed',
      color: 'error',
    })
  } finally {
    creating.value = false
  }
}

function edit(template: InvoiceTemplate): void {
  void navigateTo(`/templates/${template.id}`)
}

async function makeDefault(template: InvoiceTemplate): Promise<void> {
  try {
    const current = template.body_html !== undefined
      ? template
      : await unwrap(billing.GET('/invoice-templates/{id}', { params: { path: { id: template.id } } }))
    const updated = await unwrap(billing.PUT('/invoice-templates/{id}', {
      params: { path: { id: current.id } },
      body: {
        name: current.name,
        body_html: current.body_html,
        fields: current.fields,
        is_default: true,
      },
    }))
    queryCache.setQueryData(qk.templates.one(current.id) as EntryKey, updated)
    invalidateTemplates()
    toast.add({ title: 'Default template updated', color: 'success' })
  } catch (err) {
    toast.add({
      title: err instanceof ApiError ? err.ui.message : 'The request failed',
      color: 'error',
    })
  }
}

async function remove(template: InvoiceTemplate): Promise<void> {
  try {
    await deleteWithConfirm(confirm, {
      title: `Delete “${template.name}”?`,
      description: 'The template is removed. It must not be the default or used by a client or an open invoice.',
      run: async () => {
        await unwrap(billing.DELETE('/invoice-templates/{id}', { params: { path: { id: template.id } } }))
        invalidateTemplates()
        toast.add({ title: 'Template deleted', color: 'success' })
      },
    })
  } catch (err) {
    toast.add({
      title: err instanceof ApiError ? err.ui.message : 'The request failed',
      color: 'error',
    })
  }
}

function rowMenu(row: { original: InvoiceTemplate }): DropdownMenuItem[] {
  const template = row.original
  const menu: DropdownMenuItem[] = [
    { label: 'Edit', icon: 'i-lucide-pencil', onSelect: () => edit(template) },
  ]
  if (!template.is_default) {
    menu.push({
      label: 'Make default',
      icon: 'i-lucide-star',
      onSelect: () => { void makeDefault(template) },
    })
  }
  menu.push(
    { type: 'separator' },
    {
      label: 'Delete',
      icon: 'i-lucide-trash-2',
      color: 'error',
      onSelect: () => { void remove(template) },
    },
  )
  return menu
}

const columns: TableColumn<InvoiceTemplate>[] = [
  {
    accessorKey: 'name',
    header: 'Name',
    cell: ({ row }) => h(ULink, { to: `/templates/${row.original.id}`, class: 'font-medium' }, () => row.original.name),
  },
  {
    id: 'default',
    accessorFn: (template: InvoiceTemplate) => Boolean(template.is_default),
    header: 'Default',
    cell: ({ row }) => (row.original.is_default
      ? h(UBadge, { color: 'success', variant: 'subtle', label: 'default' })
      : h(resolveComponent('UButton'), {
          color: 'neutral',
          variant: 'ghost',
          size: 'xs',
          icon: 'i-lucide-star',
          label: 'Make default',
          // The row itself opens the editor: this button only sets the default.
          onClick: (event: MouseEvent) => {
            event.stopPropagation()
            void makeDefault(row.original)
          },
        })),
  },
  {
    accessorKey: 'clients_count',
    header: 'Clients',
    cell: ({ row }) => String(row.original.clients_count ?? 0),
  },
  {
    id: 'fields',
    accessorFn: (template: InvoiceTemplate) => template.fields?.length ?? 0,
    header: 'Custom fields',
    cell: ({ row }) => String(row.original.fields?.length ?? 0),
  },
  {
    accessorKey: 'updated_at',
    header: 'Updated',
    cell: ({ row }) => formatDateTime(row.original.updated_at),
  },
  {
    id: 'actions',
    cell: ({ row }) => h(resolveComponent('UDropdownMenu'), {
      items: rowMenu(row),
      content: { align: 'end' },
      'aria-label': `Actions for ${row.original.name}`,
    }, () => h(resolveComponent('UButton'), {
      icon: 'i-lucide-ellipsis-vertical',
      color: 'neutral',
      variant: 'ghost',
      size: 'xs',
      'aria-label': `Actions for ${row.original.name}`,
    })),
  },
]
</script>

<template>
  <UDashboardPanel id="templates">
    <template #header>
      <PageHeader title="Templates" :count="total">
        <template #actions>
          <UButton
            icon="i-lucide-plus"
            label="New template"
            :loading="creating"
            :disabled="creating"
            @click="createTemplate"
          />
        </template>
      </PageHeader>
    </template>

    <template #body>
      <UAlert
        v-if="error && items.length === 0"
        color="error"
        icon="i-lucide-circle-alert"
        title="Cannot load the templates"
        :description="error.ui.message"
      >
        <template #actions>
          <UButton
            color="neutral"
            variant="outline"
            size="xs"
            icon="i-lucide-refresh-cw"
            label="Retry"
            @click="refetch"
          />
        </template>
      </UAlert>

      <DataTable
        v-else-if="items.length > 0 || isLoading"
        :data="items"
        :columns="columns"
        :loading="isLoading"
        @row-click="template => navigateTo(`/templates/${template.id}`)"
      />

      <UEmpty
        v-else
        icon="i-lucide-file-text"
        title="No templates yet — create one to design your invoices"
        description="Templates define how invoices are laid out and which fields they contain."
      >
        <template #actions>
          <UButton
            icon="i-lucide-plus"
            label="New template"
            :loading="creating"
            :disabled="creating"
            @click="createTemplate"
          />
        </template>
      </UEmpty>

      <div v-if="total > PAGE_SIZE" class="flex justify-center">
        <UPagination
          v-model:page="page"
          :total="total"
          :items-per-page="PAGE_SIZE"
          :sibling-count="1"
          show-edges
        />
      </div>
    </template>
  </UDashboardPanel>
</template>
