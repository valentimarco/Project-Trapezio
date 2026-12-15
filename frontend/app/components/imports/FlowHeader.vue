<script setup lang="ts">
import type { DropdownMenuItem } from '@nuxt/ui'
import type { ImportJob } from '~/types'

/**
 * The flow page's navbar: Imports › file name, the status badge and the
 * Cancel / Delete menu. Cancel is hidden while committing and on terminal
 * imports; Delete only exists on terminal imports (both confirm first, in
 * the page's action composable).
 */
const props = defineProps<{
  job: ImportJob
}>()

const emit = defineEmits<{
  cancel: []
  remove: []
}>()

const TERMINAL: ReadonlySet<string> = new Set(['completed', 'failed', 'cancelled'])

const crumbs = computed(() => [
  { label: 'Imports', to: '/imports' },
  { label: props.job.file_name },
])

const statusLabel = computed(() => props.job.status.replaceAll('_', ' '))

const menuItems = computed<DropdownMenuItem[]>(() => {
  const items: DropdownMenuItem[] = []
  if (props.job.status !== 'committing' && !TERMINAL.has(props.job.status)) {
    items.push({
      label: 'Cancel',
      icon: 'i-lucide-ban',
      color: 'warning',
      onSelect: () => emit('cancel'),
    })
  }
  if (TERMINAL.has(props.job.status)) {
    items.push(
      { type: 'separator' },
      {
        label: 'Delete',
        icon: 'i-lucide-trash-2',
        color: 'error',
        onSelect: () => emit('remove'),
      },
    )
  }
  return items
})
</script>

<template>
  <PageHeader>
    <template #title>
      <div class="flex min-w-0 items-center gap-3">
        <UBreadcrumb :items="crumbs" />
        <UBadge :color="statusColor('import', job.status)" variant="subtle" :label="statusLabel" class="shrink-0" />
      </div>
    </template>

    <UDropdownMenu
      v-if="menuItems.length"
      :items="menuItems"
      :content="{ align: 'end' }"
      :aria-label="`Actions for ${job.file_name}`"
    >
      <UButton
        icon="i-lucide-ellipsis-vertical"
        color="neutral"
        variant="ghost"
        :aria-label="`Actions for ${job.file_name}`"
      />
    </UDropdownMenu>
  </PageHeader>
</template>
