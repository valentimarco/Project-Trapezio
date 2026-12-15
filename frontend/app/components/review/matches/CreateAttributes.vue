<script setup lang="ts">
import type { MatchEntity } from '~/types'
import type { MatchDraftValue } from '~/utils/matchDraft'
import { createAttributeFields, normalizeAttribute } from '~/utils/matches'

/**
 * The inline create form of one match (wireframe *Review 2*: "UForm ·
 * attributes (required flagged)"): one field per entity attribute, the
 * required ones marked and validated, prefilled from the match's attributes
 * (candidate names may be suggested from source_display by the card; role is
 * never suggested).
 *
 * Nothing is sent from here: "Save as new" normalizes the fields and emits
 * the attributes, and the card sends the single `create` decision. Every
 * field change also emits the current values so the card can persist the
 * draft while the user types.
 */

const props = defineProps<{
  entity: MatchEntity
  attributes?: Record<string, unknown>
  loading?: boolean
}>()

const emit = defineEmits<{
  save: [attributes: Record<string, unknown>]
  cancel: []
  'update:values': [values: Record<string, MatchDraftValue>]
}>()

type FieldValue = MatchDraftValue

const fields = createAttributeFields(props.entity)

function initial(field: { key: string; input: string }): FieldValue {
  const raw = props.attributes?.[field.key]
  if (field.input === 'tags') {
    if (Array.isArray(raw)) return raw.map(item => String(item))
    if (typeof raw === 'string' && raw.trim()) {
      return raw.split(/[,;]/).map(item => item.trim()).filter(item => item !== '')
    }
    return []
  }
  if (field.input === 'switch') return raw === true || raw === 'true'
  return raw === undefined || raw === null ? '' : String(raw)
}

const values = reactive<Record<string, FieldValue>>(
  Object.fromEntries(fields.map(field => [field.key, initial(field)])),
)
const errors = reactive<Record<string, string>>({})

function emitValues(): void {
  const snapshot: Record<string, MatchDraftValue> = {}
  for (const [key, value] of Object.entries(values)) {
    snapshot[key] = Array.isArray(value) ? [...value] : value
  }
  emit('update:values', snapshot)
}

function setValue(key: string, value: FieldValue): void {
  values[key] = value
  emitValues()
}

function textValue(key: string): string {
  const value = values[key]
  return typeof value === 'string' ? value : ''
}

function tagValue(key: string): string[] {
  const value = values[key]
  return Array.isArray(value) ? value : []
}

function boolValue(key: string): boolean {
  return values[key] === true
}

function helpFor(field: { input: string }): string | undefined {
  switch (field.input) {
    case 'percent':
      return '0 to 100, e.g. 15,50'
    case 'date':
      return 'YYYY-MM-DD'
    case 'tags':
      return 'Press Enter after each email'
    default:
      return undefined
  }
}

function submit(): void {
  for (const key of Object.keys(errors)) delete errors[key]
  const attributes: Record<string, unknown> = {}
  for (const field of fields) {
    const result = normalizeAttribute(field, values[field.key])
    if (result.error) errors[field.key] = result.error
    else if (result.value !== undefined) attributes[field.key] = result.value
  }
  if (Object.keys(errors).length) return
  emit('save', attributes)
}
</script>

<template>
  <UForm :state="values" class="space-y-3" @submit="submit">
    <UFormField
      v-for="field in fields"
      :key="field.key"
      :label="field.label"
      :required="field.required"
      :help="helpFor(field)"
      :error="errors[field.key]"
    >
      <UInput
        v-if="field.input === 'text' || field.input === 'percent' || field.input === 'date' || field.input === 'email'"
        :model-value="textValue(field.key)"
        :type="field.input === 'email' ? 'email' : 'text'"
        :placeholder="field.input === 'percent' ? '15,50' : field.input === 'date' ? 'YYYY-MM-DD' : undefined"
        class="w-full"
        @update:model-value="value => setValue(field.key, value)"
      />
      <UInputTags
        v-else-if="field.input === 'tags'"
        :model-value="tagValue(field.key)"
        placeholder="name@example.com"
        class="w-full"
        @update:model-value="value => setValue(field.key, value)"
      />
      <USwitch
        v-else-if="field.input === 'switch'"
        :model-value="boolValue(field.key)"
        @update:model-value="value => setValue(field.key, value)"
      />
    </UFormField>

    <div class="flex justify-end gap-2">
      <UButton
        type="button"
        color="neutral"
        variant="outline"
        label="Cancel"
        :disabled="loading"
        @click="emit('cancel')"
      />
      <UButton type="submit" label="Save as new" :loading="loading" />
    </div>
  </UForm>
</template>
