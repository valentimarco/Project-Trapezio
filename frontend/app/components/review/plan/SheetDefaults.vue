<script setup lang="ts">
import { TARGETS } from '~/utils/plan'

/**
 * Sheet-level values for targets the file lacks (wireframe *Review 1*,
 * "Sheet defaults"): a small list of `target = value` rows with add and
 * remove. `extra` and `ignore` are not defaults, so they are not offered.
 */
const props = defineProps<{
  defaults?: Record<string, string>
}>()

const emit = defineEmits<{
  'update:defaults': [defaults: Record<string, string>]
}>()

const targets: string[] = [...TARGETS].filter(target => target !== 'extra' && target !== 'ignore')

interface DefaultRow {
  target: string
  value: string
}

const rows = ref<DefaultRow[]>([])

watch(() => props.defaults, (next) => {
  const candidate = Object.entries(next ?? {}).map(([target, value]) => ({ target, value }))
  if (JSON.stringify(candidate) !== JSON.stringify(rows.value)) rows.value = candidate
}, { immediate: true, deep: true })

function emitDefaults(): void {
  const next: Record<string, string> = {}
  for (const row of rows.value) {
    if (row.target) next[row.target] = row.value
  }
  emit('update:defaults', next)
}

function add(): void {
  const used = new Set(rows.value.map(row => row.target))
  const free = targets.find(target => !used.has(target)) ?? ''
  rows.value.push({ target: free, value: '' })
}

function remove(index: number): void {
  rows.value.splice(index, 1)
  emitDefaults()
}

function setTarget(row: DefaultRow, value: unknown): void {
  row.target = typeof value === 'string' ? value : ''
  emitDefaults()
}

function setValue(row: DefaultRow, value: string | number): void {
  row.value = String(value)
  emitDefaults()
}
</script>

<template>
  <UCard title="Sheet defaults" description="Values this file does not carry, applied to every row of the sheet.">
    <div v-if="rows.length" class="space-y-2">
      <div v-for="(row, index) in rows" :key="index" class="flex flex-wrap items-center gap-2">
        <USelectMenu
          :model-value="row.target"
          :items="targets"
          placeholder="Target"
          class="w-56"
          @update:model-value="value => setTarget(row, value)"
        />
        <UInput
          :model-value="row.value"
          placeholder="Value"
          class="w-64"
          @update:model-value="value => setValue(row, value)"
        />
        <UButton
          icon="i-lucide-trash-2"
          color="neutral"
          variant="ghost"
          size="xs"
          :aria-label="`Remove default ${row.target || index + 1}`"
          @click="remove(index)"
        />
      </div>
    </div>
    <p v-else class="text-muted text-sm">
      No sheet defaults.
    </p>

    <template #footer>
      <UButton
        icon="i-lucide-plus"
        color="neutral"
        variant="outline"
        size="xs"
        label="Add default"
        @click="add"
      />
    </template>
  </UCard>
</template>
