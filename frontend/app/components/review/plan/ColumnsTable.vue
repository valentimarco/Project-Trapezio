<script setup lang="ts">
import type { TableColumn } from '@nuxt/ui'
import type { PlanColumn, PlanSheet, SheetPlan, Target } from '~/types'
import { PARSERS, TARGETS, parserOptionsSchema, setColumnParser, setColumnTarget } from '~/utils/plan'

/**
 * The column plan (wireframe *Review 1*): index, header, non-empty fill,
 * target and parser selects, the per-parser options popover, and the LLM
 * confidence with its rationale. Fill comes from `column_stats.fill` and
 * `total_rows` as an integer percent; no value is ever summed or parsed.
 */
const props = defineProps<{
  sheet: PlanSheet
}>()

const emit = defineEmits<{
  'update:plan': [plan: SheetPlan]
}>()

const targets = [...TARGETS]
const parsers = [...PARSERS]

const columns: TableColumn<PlanColumn>[] = [
  { accessorKey: 'index', header: '#' },
  { accessorKey: 'header', header: 'Header' },
  { id: 'fill', header: 'Fill' },
  { id: 'target', header: 'Target' },
  { id: 'parser', header: 'Parser' },
  { id: 'options', header: 'Options' },
  { id: 'confidence', header: 'Confidence' },
]

const rows = computed(() => props.sheet.plan.columns)

function fillPercent(index: number): number {
  const total = props.sheet.total_rows
  if (!total) return 0
  return Math.floor(((props.sheet.column_stats.fill?.[index] ?? 0) * 100) / total)
}

function changeTarget(index: number, value: unknown): void {
  if (typeof value !== 'string') return
  emit('update:plan', setColumnTarget(props.sheet.plan, index, value as Target))
}

function changeParser(index: number, value: unknown): void {
  if (typeof value !== 'string') return
  emit('update:plan', setColumnParser(props.sheet.plan, index, value as PlanColumn['parser']))
}

function changeOptions(index: number, parser: PlanColumn['parser'], options: Record<string, unknown>): void {
  emit('update:plan', setColumnParser(props.sheet.plan, index, parser, options))
}

function hasOptions(parser: PlanColumn['parser']): boolean {
  return parserOptionsSchema(parser).length > 0
}

function confidenceColor(value: number): 'success' | 'warning' | 'error' {
  if (value >= 0.8) return 'success'
  if (value >= 0.5) return 'warning'
  return 'error'
}
</script>

<template>
  <UTable :data="rows" :columns="columns">
    <template #fill-cell="{ row }">
      <div class="flex min-w-28 items-center gap-2">
        <UProgress :model-value="fillPercent(row.original.index)" size="xs" class="w-16" />
        <span class="text-muted text-xs whitespace-nowrap tabular-nums">{{ fillPercent(row.original.index) }}%</span>
      </div>
    </template>

    <template #target-cell="{ row }">
      <USelectMenu
        :model-value="row.original.target"
        :items="targets"
        class="w-52"
        @update:model-value="value => changeTarget(row.original.index, value)"
      />
    </template>

    <template #parser-cell="{ row }">
      <USelect
        :model-value="row.original.parser"
        :items="parsers"
        class="w-32"
        @update:model-value="value => changeParser(row.original.index, value)"
      />
    </template>

    <template #options-cell="{ row }">
      <UPopover v-if="hasOptions(row.original.parser)" :content="{ align: 'end' }">
        <UButton
          icon="i-lucide-settings-2"
          color="neutral"
          variant="ghost"
          size="xs"
          :aria-label="`Options for ${row.original.header}`"
        />
        <template #content>
          <ParserOptions
            :parser="row.original.parser"
            :options="row.original.parser_options ?? {}"
            @update:options="options => changeOptions(row.original.index, row.original.parser, options)"
          />
        </template>
      </UPopover>
      <span v-else class="text-muted">—</span>
    </template>

    <template #confidence-cell="{ row }">
      <template v-if="typeof row.original.confidence === 'number'">
        <UTooltip v-if="row.original.rationale" :text="row.original.rationale">
          <UBadge
            :color="confidenceColor(row.original.confidence)"
            variant="subtle"
            :label="row.original.confidence.toFixed(2)"
          />
        </UTooltip>
        <UBadge
          v-else
          :color="confidenceColor(row.original.confidence)"
          variant="subtle"
          :label="row.original.confidence.toFixed(2)"
        />
      </template>
      <span v-else class="text-muted">—</span>
    </template>
  </UTable>
</template>
