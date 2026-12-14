<script setup lang="ts">
import type { TemplateField } from '~/types'

/**
 * The template's custom fields: key, label, input kind, required badge,
 * edit and remove. Removing a field whose `fields.<key>` marker is still
 * used in the body asks for confirmation first.
 */
const props = defineProps<{
  fields: TemplateField[]
  usedKeys: string[]
}>()

const emit = defineEmits<{ 'update:fields': [fields: TemplateField[]] }>()

const confirm = useConfirm()
const modalOpen = ref(false)
const editing = ref<TemplateField | null>(null)

const existingKeys = computed(() => props.fields.map(field => field.key))

function openAdd(): void {
  editing.value = null
  modalOpen.value = true
}

function openEdit(field: TemplateField): void {
  editing.value = field
  modalOpen.value = true
}

function onSave(field: TemplateField, originalKey: string | null): void {
  const next = props.fields.map(item => ({ ...item }))
  if (originalKey === null) {
    next.push(field)
  } else {
    const index = next.findIndex(item => item.key === originalKey)
    if (index === -1) next.push(field)
    else next[index] = field
  }
  emit('update:fields', next)
}

async function remove(field: TemplateField): Promise<void> {
  const marker = `fields.${field.key}`
  if (props.usedKeys.includes(marker)) {
    const confirmed = await confirm({
      title: `Remove “${field.label}”?`,
      description: `The body still uses ${marker}. Remove the field anyway? The marker stays in the body.`,
      confirmLabel: 'Remove',
      danger: true,
    })
    if (!confirmed) return
  }
  emit('update:fields', props.fields.filter(item => item.key !== field.key).map(item => ({ ...item })))
}
</script>

<template>
  <UCard title="Custom fields">
    <div v-if="fields.length === 0" class="text-sm text-muted">
      No custom fields yet.
    </div>

    <ul v-else class="flex flex-col divide-y divide-default">
      <li v-for="field in fields" :key="field.key" class="flex items-center gap-2 py-2">
        <div class="flex min-w-0 flex-1 flex-col">
          <div class="flex flex-wrap items-center gap-2">
            <span class="font-mono text-xs text-muted">{{ field.key }}</span>
            <UBadge v-if="field.required" color="warning" variant="subtle" label="required" />
          </div>
          <span class="truncate text-sm">{{ field.label }}</span>
        </div>

        <span class="text-xs text-muted">{{ field.input }}</span>

        <UTooltip text="Edit">
          <UButton
            icon="i-lucide-pencil"
            color="neutral"
            variant="ghost"
            size="xs"
            :aria-label="`Edit ${field.label}`"
            @click="openEdit(field)"
          />
        </UTooltip>

        <UTooltip text="Remove">
          <UButton
            icon="i-lucide-trash-2"
            color="error"
            variant="ghost"
            size="xs"
            :aria-label="`Remove ${field.key}`"
            @click="remove(field)"
          />
        </UTooltip>
      </li>
    </ul>

    <template #footer>
      <UButton
        icon="i-lucide-plus"
        color="neutral"
        variant="outline"
        label="Add custom field"
        @click="openAdd"
      />
    </template>

    <CustomFieldModal
      v-model:open="modalOpen"
      :field="editing"
      :existing-keys="existingKeys"
      :used-keys="usedKeys"
      @save="onSave"
    />
  </UCard>
</template>
