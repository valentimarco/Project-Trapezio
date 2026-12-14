<script setup lang="ts">
import type { DropdownMenuItem } from '@nuxt/ui'
import type { ConflictEntity, ConflictWithOwner } from '~/types'

/**
 * One field's conflicts inside Review 3's accordion (wireframe *Review 3*:
 * the field's rows and its bulk actions).
 *
 * The bulk menu loads every conflict of the entity + field in the shell, so
 * this component only says which decision and, when the billing contract's
 * `owner` is present, which client it is for. It is offered only where a
 * `db_vs_file` conflict exists; "For client…" appears only with owners.
 */

const props = defineProps<{
  importId: string
  entity: ConflictEntity
  field: string
  items: ConflictWithOwner[]
  decisions: Record<string, 'take_file' | 'keep_db'>
  chosen: Record<string, string>
  pendingIds: Record<string, boolean>
  errors: Record<string, { message?: string; list: string[]; fields: Record<string, string> }>
  owners: { id: string; label: string }[]
  bulkPending?: boolean
  matchName: (id: string) => string | undefined
  sheetName: (index: number) => string | undefined
}>()

const emit = defineEmits<{
  decide: [conflict: ConflictWithOwner, decision: 'take_file' | 'keep_db']
  pick: [conflict: ConflictWithOwner, value: string]
  bulk: [input: { decision: 'take_file' | 'keep_db'; client?: { id: string; label: string } }]
}>()

const hasDbVsFile = computed(() => props.items.some(conflict => conflict.kind === 'db_vs_file'))

const bulkItems = computed<DropdownMenuItem[][]>(() => {
  if (!hasDbVsFile.value) return []
  const groups: DropdownMenuItem[][] = [[
    {
      label: 'All: take file',
      icon: 'i-lucide-file-check-2',
      onSelect: () => emit('bulk', { decision: 'take_file' }),
    },
    {
      label: 'All: keep database',
      icon: 'i-lucide-database',
      onSelect: () => emit('bulk', { decision: 'keep_db' }),
    },
  ]]

  if (props.owners.length) {
    groups.push([{
      label: 'For client…',
      icon: 'i-lucide-building-2',
      children: props.owners.map(owner => ({
        label: owner.label,
        children: [[
          {
            label: 'Take file',
            onSelect: () => emit('bulk', { decision: 'take_file', client: owner }),
          },
          {
            label: 'Keep database',
            onSelect: () => emit('bulk', { decision: 'keep_db', client: owner }),
          },
        ]],
      })),
    }])
  }

  return groups
})
</script>

<template>
  <div class="space-y-4">
    <div class="flex flex-wrap items-center gap-3">
      <UDropdownMenu v-if="bulkItems.length" :items="bulkItems" :disabled="bulkPending">
        <UButton
          color="neutral"
          variant="outline"
          size="xs"
          icon="i-lucide-list-checks"
          label="Bulk"
          :loading="bulkPending"
        />
      </UDropdownMenu>
      <span class="text-muted text-xs">
        {{ items.length }} {{ items.length === 1 ? 'conflict' : 'conflicts' }} on this page
      </span>
    </div>

    <DbVsFileRow
      v-for="conflict in items.filter(item => item.kind === 'db_vs_file')"
      :key="conflict.id"
      :import-id="importId"
      :conflict="conflict"
      :decision="decisions[conflict.id] ?? conflict.decision"
      :match-name="matchName"
      :sheet-name="sheetName"
      :pending="!!pendingIds[conflict.id]"
      :error="errors[conflict.id]"
      @decide="decision => emit('decide', conflict, decision)"
    />

    <WithinFileRow
      v-for="conflict in items.filter(item => item.kind === 'within_file')"
      :key="conflict.id"
      :conflict="conflict"
      :chosen="chosen[conflict.id] ?? conflict.chosen_value"
      :match-name="matchName"
      :sheet-name="sheetName"
      :pending="!!pendingIds[conflict.id]"
      :error="errors[conflict.id]"
      @pick="value => emit('pick', conflict, value)"
    />
  </div>
</template>
