<script setup lang="ts">
import type { Row, RowIssue } from '~/types'
import { mergeRowFormValues } from '~/utils/matches'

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
const raws = reactive<Record<string, string>>({})
const dirty = new Set<string>()
let signature = ''

/**
 * A refetch delivers new issue objects for the same fields. Only an actual
 * change to the `[field, raw]` set re-merges: dirty keys keep what the user
 * typed, untouched keys take the new raw, removed keys go, new keys prefill.
 */
watch(fields, (list) => {
  for (const item of list) raws[item.field] = item.raw
  const nextSignature = JSON.stringify(list.map(item => [item.field, item.raw]))
  if (nextSignature === signature) return
  signature = nextSignature

  const merged = mergeRowFormValues(
    { ...values },
    dirty,
    list.map(item => ({ key: item.field, raw: item.raw })),
  )
  for (const key of Object.keys(values)) delete values[key]
  Object.assign(values, merged)
  for (const key of [...dirty]) {
    if (!(key in merged)) dirty.delete(key)
  }
}, { immediate: true })

function onInput(field: string, value: string): void {
  values[field] = value
  if (value === raws[field]) dirty.delete(field)
  else dirty.add(field)
}

function submit(): void {
  const changed: Record<string, string> = {}
  for (const item of fields.value) {
    if (values[item.field] !== raws[item.field]) changed[item.field] = values[item.field] ?? ''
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
      <UInput
        :model-value="values[item.field] ?? ''"
        class="w-full"
        @update:model-value="value => onInput(item.field, value)"
      />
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
