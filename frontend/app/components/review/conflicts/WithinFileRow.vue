<script setup lang="ts">
import type { ConflictWithOwner } from '~/types'
import { conflictLabel, optionLabel, parseRowPairs } from '~/utils/conflicts'

/**
 * One `within_file` conflict (wireframe *Review 3*: the values as a
 * `URadioGroup`, each with the source rows as `UBadge`s).
 *
 * The radio value is the option's raw value: a `candidate.name` option is
 * sent exactly as received (JSON text, any key order), never its display
 * label. `chosen` is the server's pick or the just-sent one.
 */

const props = defineProps<{
  conflict: ConflictWithOwner
  chosen: string | null
  matchName: (id: string) => string | undefined
  sheetName: (index: number) => string | undefined
  pending?: boolean
  error?: { message?: string; list: string[]; fields: Record<string, string> }
}>()

const emit = defineEmits<{
  pick: [value: string]
}>()

const optionItems = computed(() => (props.conflict.options ?? []).map((option, index) => {
  const rows = parseRowPairs(option.rows).map(pair => ({
    ...pair,
    label: `${props.sheetName(pair.sheetIndex) ?? `Sheet ${pair.sheetIndex}`} r${pair.row}`,
  }))
  return {
    // The radio value is the option's index: a JSON `candidate.name` value
    // is not a valid DOM id (`for="…{"first_name":…}"`), and the raw option
    // value is what `pick` sends to the API.
    value: String(index),
    label: optionLabel(props.conflict, option, props.matchName),
    rows,
  }
}))

const selected = computed(() => {
  const current = props.chosen ?? props.conflict.chosen_value
  const index = (props.conflict.options ?? []).findIndex(option => option.value === current)
  return index < 0 ? '' : String(index)
})

const label = computed(() => conflictLabel(props.conflict, {
  matchName: props.matchName,
  sheetName: props.sheetName,
}))

function pick(value: unknown): void {
  if (props.pending) return
  const option = (props.conflict.options ?? [])[Number(value)]
  if (option) emit('pick', option.value)
}
</script>

<template>
  <div class="space-y-2" :data-conflict-id="conflict.id">
    <div class="flex flex-wrap items-center gap-2">
      <span class="text-sm font-medium">{{ label }}</span>
      <UBadge color="neutral" variant="subtle" label="within file" />
      <span v-if="pending" class="text-muted text-xs">Saving…</span>
    </div>

    <URadioGroup
      :model-value="selected"
      :items="optionItems"
      :disabled="pending"
      @update:model-value="pick"
    >
      <template #label="{ item }">
        <span class="flex flex-wrap items-center gap-2">
          <span>{{ item.label }}</span>
          <UBadge
            v-for="source in item.rows.slice(0, 3)"
            :key="`${source.sheetIndex}:${source.row}`"
            color="neutral"
            variant="subtle"
            size="sm"
            :label="source.label"
          />
          <UBadge
            v-if="item.rows.length > 3"
            color="neutral"
            variant="subtle"
            size="sm"
            :label="`+${item.rows.length - 3}`"
          />
        </span>
      </template>
    </URadioGroup>

    <UAlert
      v-if="error"
      color="error"
      icon="i-lucide-circle-alert"
      :title="error.message ?? 'The decision was refused'"
    >
      <template v-if="error.list.length || Object.keys(error.fields).length" #description>
        <ul class="list-disc space-y-1 pl-4">
          <li v-for="message in error.list" :key="message">
            {{ message }}
          </li>
          <li v-for="(message, field) in error.fields" :key="field">
            {{ field }}: {{ message }}
          </li>
        </ul>
      </template>
    </UAlert>
  </div>
</template>
