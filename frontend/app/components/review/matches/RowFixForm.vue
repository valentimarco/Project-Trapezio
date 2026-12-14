<script setup lang="ts">
import type { Row, RowIssue } from '~/types'

/**
 * The expanded row's fix form (wireframe *Review 2*: "UForm keyed by plan
 * target"): one `UInput` per distinct `issues[].field`, prefilled with the
 * issue's raw text, the field as label and the issue message as help.
 *
 * Save emits the values the user changed and Skip emits nothing: the table
 * owns the PATCH and the refetch. An untouched prefilled value is the raw
 * the server already has, so it is not sent again.
 */

const props = defineProps<{
  row: Row
  pending?: boolean
}>()

const emit = defineEmits<{
  save: [values: Record<string, string>]
  skip: []
}>()

interface IssueField {
  field: string
  raw: string
  help: string
}

const fields = computed<IssueField[]>(() => {
  const byField = new Map<string, RowIssue[]>()
  for (const issue of props.row.issues) {
    if (!issue.field) continue
    const list = byField.get(issue.field) ?? []
    list.push(issue)
    byField.set(issue.field, list)
  }
  return [...byField.entries()].map(([field, issues]) => ({
    field,
    raw: issues[0]?.raw ?? '',
    help: issues.map(issue => issue.message ?? issue.code ?? '').filter(Boolean).join(' · '),
  }))
})

const values = reactive<Record<string, string>>({})
const initialValues = reactive<Record<string, string>>({})

watch(fields, (list) => {
  for (const key of Object.keys(values)) delete values[key]
  for (const key of Object.keys(initialValues)) delete initialValues[key]
  for (const item of list) {
    values[item.field] = item.raw
    initialValues[item.field] = item.raw
  }
}, { immediate: true })

function submit(): void {
  const changed: Record<string, string> = {}
  for (const item of fields.value) {
    if (values[item.field] !== initialValues[item.field]) changed[item.field] = values[item.field] ?? ''
  }
  emit('save', changed)
}
</script>

<template>
  <UForm :state="values" class="space-y-3" @submit="submit">
    <UFormField
      v-for="item in fields"
      :key="item.field"
      :label="item.field"
      :help="item.help || undefined"
    >
      <UInput v-model="values[item.field]" class="w-full" />
    </UFormField>

    <UAlert
      v-if="!fields.length"
      color="warning"
      icon="i-lucide-triangle-alert"
      title="No field can be edited here"
      description="Skip the row or fix it in the source file."
    />

    <div class="flex justify-end gap-2">
      <UButton
        type="button"
        color="neutral"
        variant="outline"
        label="Skip row"
        :disabled="pending"
        @click="emit('skip')"
      />
      <UButton type="submit" label="Save" :loading="pending" :disabled="!fields.length" />
    </div>
  </UForm>
</template>
