<script setup lang="ts">
import type { InvoiceTemplate, Rule, RuleType, RuleTypeInfo } from '~/types'
import { canAdd } from '~/utils/rules'

/**
 * The right column of the Rules tab: the block palette from `GET /rule-types`
 * (one button per type, disabled at `max_per_client`, tooltip with the
 * description and the limit) and the client's invoice template picker.
 */

const props = defineProps<{
  types: RuleTypeInfo[]
  rules: Rule[]
  templateId: string | null
  templates: InvoiceTemplate[]
  templatesHint?: string
  loading?: boolean
}>()

const emit = defineEmits<{
  add: [type: RuleType]
  'update:templateId': [value: string | null]
}>()

interface TemplateItem {
  label: string
  value: string | null
}

const templateItems = computed<TemplateItem[]>(() => [
  { label: 'Default template', value: null },
  ...props.templates.map(template => ({ label: template.name, value: template.id })),
])

function tooltipText(info: RuleTypeInfo): string {
  if (canAdd(info.type, props.rules, props.types)) return info.description
  return `${info.description} Only ${info.max_per_client} allowed`
}

function setTemplate(value: unknown): void {
  if (value === null || value === undefined) {
    emit('update:templateId', null)
    return
  }
  if (typeof value === 'object' && 'value' in value) {
    const inner = (value as { value: unknown }).value
    emit('update:templateId', typeof inner === 'string' ? inner : null)
    return
  }
  emit('update:templateId', typeof value === 'string' ? value : null)
}
</script>

<template>
  <div class="flex flex-col gap-4">
    <UCard title="Add a block">
      <div v-if="loading && types.length === 0" class="flex flex-col gap-2">
        <USkeleton class="h-8 w-full" />
        <USkeleton class="h-8 w-full" />
        <USkeleton class="h-8 w-full" />
      </div>
      <div v-else class="flex flex-col gap-2">
        <UTooltip
          v-for="info in types"
          :key="info.type"
          :text="tooltipText(info)"
        >
          <span class="inline-flex w-full">
            <UButton
              block
              color="neutral"
              variant="outline"
              icon="i-lucide-plus"
              :label="info.label"
              :disabled="!canAdd(info.type, rules, types)"
              class="w-full"
              @click="emit('add', info.type)"
            />
          </span>
        </UTooltip>
      </div>
    </UCard>

    <UFormField label="Invoice template" :help="templatesHint">
      <USelectMenu
        :model-value="templateId"
        :items="templateItems"
        value-key="value"
        placeholder="Default template"
        class="w-full"
        @update:model-value="setTemplate"
      />
    </UFormField>
  </div>
</template>
