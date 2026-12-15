<script setup lang="ts">
import type { Parser } from '~/types'
import { parserOptionsSchema } from '~/utils/plan'

/**
 * The small form behind a column's *Options* popover. The fields come from
 * `parserOptionsSchema`, so the form follows the API's per-parser options:
 * date `formats`/`granularity`, percent `scale`, money `locale`,
 * full_name `order`, email_list `separator`. Empty values are dropped from
 * the emitted object rather than sent as blank strings.
 */
const props = defineProps<{
  parser: Parser
  options: Record<string, unknown>
}>()

const emit = defineEmits<{
  'update:options': [options: Record<string, unknown>]
}>()

const fields = computed(() => parserOptionsSchema(props.parser))

const state = reactive<Record<string, unknown>>({ ...props.options })

watch(() => props.options, (next) => {
  for (const key of Object.keys(state)) {
    if (!(key in next)) delete state[key]
  }
  Object.assign(state, next)
}, { deep: true })

watch(fields, (next) => {
  for (const key of Object.keys(state)) {
    if (!next.some(field => field.key === key)) delete state[key]
  }
})

function asText(key: string): string {
  const value = state[key]
  return typeof value === 'string' ? value : typeof value === 'number' ? String(value) : ''
}

function asList(key: string): string[] {
  const value = state[key]
  return Array.isArray(value) ? value.filter((item): item is string => typeof item === 'string') : []
}

function set(key: string, value: unknown): void {
  const empty = value === undefined || value === null || value === '' || (Array.isArray(value) && value.length === 0)
  if (empty) delete state[key]
  else state[key] = value
  emit('update:options', { ...state })
}
</script>

<template>
  <UForm :state="state" class="w-64 space-y-3 p-3">
    <UFormField v-for="field in fields" :key="field.key" :label="field.label">
      <USelectMenu
        v-if="field.type === 'multiselect'"
        :items="[...(field.options ?? [])]"
        :model-value="asList(field.key)"
        multiple
        class="w-full"
        @update:model-value="value => set(field.key, value)"
      />
      <USelect
        v-else-if="field.type === 'select'"
        :items="[...(field.options ?? [])]"
        :model-value="asText(field.key)"
        class="w-full"
        @update:model-value="value => set(field.key, value)"
      />
      <UInput
        v-else
        :model-value="asText(field.key)"
        :placeholder="field.placeholder"
        class="w-full"
        @update:model-value="value => set(field.key, String(value))"
      />
    </UFormField>
  </UForm>
</template>
