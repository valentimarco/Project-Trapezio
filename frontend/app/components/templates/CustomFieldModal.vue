<script setup lang="ts">
import type { TemplateField } from '~/types'
import { canRenameFieldKey } from '~/utils/templateHtml'

/**
 * Add or edit a template custom field (`fields.<key>` marker). The key
 * follows the contract pattern `^[a-z][a-z0-9_]{0,39}$` and must be unique
 * among the template's fields; the label is required (max 100). A field
 * whose key is still used in the body keeps its key read-only.
 */
const props = withDefaults(defineProps<{
  field?: TemplateField | null
  existingKeys: string[]
  usedKeys?: string[]
}>(), {
  usedKeys: () => [],
})

const open = defineModel<boolean>('open', { default: false })
const emit = defineEmits<{ save: [field: TemplateField, originalKey: string | null] }>()

const INPUT_KINDS: TemplateField['input'][] = ['text', 'money', 'percent', 'date', 'email', 'int']
const KEY_PATTERN = /^[a-z][a-z0-9_]{0,39}$/

const form = reactive({
  key: '',
  label: '',
  input: 'text' as TemplateField['input'],
  required: false,
})
const errors = ref<Record<string, string>>({})

function seed(): void {
  form.key = props.field?.key ?? ''
  form.label = props.field?.label ?? ''
  form.input = props.field?.input ?? 'text'
  form.required = props.field?.required ?? false
  errors.value = {}
}

watch([open, () => props.field?.key], ([isOpen]) => {
  if (isOpen) seed()
}, { immediate: true })

const title = computed(() => (props.field ? 'Edit custom field' : 'Add custom field'))

const keyLocked = computed(() => !canRenameFieldKey(props.field?.key, props.usedKeys))

const keyHelp = computed(() => (keyLocked.value
  ? 'This field is used in the body — remove its markers or create a new field to change the key'
  : 'Lowercase letters, digits and underscores, e.g. crm_id'))

function resolvedKey(): string {
  if (keyLocked.value && props.field) return props.field.key
  return form.key.trim()
}

function validate(): boolean {
  const next: Record<string, string> = {}
  const key = resolvedKey()
  const label = form.label.trim()
  if (key === '') next.key = 'A key is required'
  else if (!KEY_PATTERN.test(key)) next.key = 'Use lowercase letters, digits and underscores, starting with a letter (max 40)'
  else if (key !== props.field?.key && props.existingKeys.includes(key)) next.key = 'This key is already used'
  if (label === '') next.label = 'A label is required'
  else if (label.length > 100) next.label = 'The label must be at most 100 characters'
  errors.value = next
  return Object.keys(next).length === 0
}

function submit(): void {
  if (!validate()) return
  const originalKey = props.field?.key ?? null
  emit('save', {
    key: resolvedKey(),
    label: form.label.trim(),
    input: form.input,
    required: form.required,
  }, originalKey)
  open.value = false
}
</script>

<template>
  <UModal
    v-model:open="open"
    :title="title"
    :description="props.field ? 'Update this custom field.' : 'A custom field is filled on each invoice that uses the template.'"
    :ui="{ footer: 'justify-end' }"
  >
    <template #body>
      <UForm :state="form" class="flex flex-col gap-4" @submit="submit">
        <UFormField label="Key" name="key" required :help="keyHelp" :error="errors.key">
          <UInput
            v-model="form.key"
            placeholder="crm_id"
            maxlength="40"
            autocomplete="off"
            class="w-full"
            :readonly="keyLocked"
          />
        </UFormField>

        <UFormField label="Label" name="label" required :error="errors.label">
          <UInput v-model="form.label" placeholder="CRM id" maxlength="100" class="w-full" />
        </UFormField>

        <UFormField label="Input" name="input">
          <USelect v-model="form.input" :items="INPUT_KINDS" class="w-full" />
        </UFormField>

        <UFormField label="Required" name="required">
          <USwitch v-model="form.required" label="Required on invoices" />
        </UFormField>

        <button type="submit" class="sr-only" tabindex="-1" aria-hidden="true">
          {{ title }}
        </button>
      </UForm>
    </template>

    <template #footer>
      <UButton color="neutral" variant="outline" label="Cancel" @click="open = false" />
      <UButton :label="props.field ? 'Save field' : 'Add field'" @click="submit" />
    </template>
  </UModal>
</template>
