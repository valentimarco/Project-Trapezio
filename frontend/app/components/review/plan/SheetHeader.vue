<script setup lang="ts">
import type { PlanSheet, SheetPlan, SheetRole } from '~/types'
import { ROLES, ROLE_HELP } from '~/utils/plan'

/**
 * The sheet's own facts above the column table (wireframe *Review 1*,
 * "Header Config"): role, continuation parent (only for a continuation),
 * header row (0 only for a skipped sheet), where the plan came from, and the
 * all-empty columns the profiler hid. Every role option and the current role
 * show an info tooltip with what the role does. Every change emits a new
 * `SheetPlan`; the parent owns the debounced save.
 */
const props = defineProps<{
  sheet: PlanSheet
  others: { id: string, name: string }[]
}>()

const emit = defineEmits<{
  'update:plan': [plan: SheetPlan]
}>()

const plan = computed(() => props.sheet.plan)
const otherNames = computed(() => props.others.map(sheet => sheet.name))
const pruned = computed(() => props.sheet.column_stats.pruned ?? [])

const roleItems = computed(() => ROLES.map(role => ({
  label: role,
  value: role,
  help: ROLE_HELP[role],
})))

const sourceLabel = computed(() => {
  if (props.sheet.mapping_id) return 'remembered layout'
  switch (props.sheet.plan_source) {
    case 'memory': return 'remembered layout'
    case 'none': return 'none'
    default: return 'LLM'
  }
})

const sourceColor = computed(() => {
  if (props.sheet.mapping_id || props.sheet.plan_source === 'memory') return 'success'
  return props.sheet.plan_source === 'llm' ? 'info' : 'neutral'
})

function setRole(value: unknown): void {
  const role = value as SheetRole
  emit('update:plan', {
    ...plan.value,
    role,
    continuation_of: role === 'continuation' ? plan.value.continuation_of ?? null : null,
    header_row: role === 'skip' ? plan.value.header_row : Math.max(1, plan.value.header_row),
  })
}

function setContinuation(value: unknown): void {
  emit('update:plan', {
    ...plan.value,
    continuation_of: value === undefined || value === null || value === '' ? null : String(value),
  })
}

function setHeaderRow(value: unknown): void {
  const row = typeof value === 'number' && Number.isFinite(value) ? Math.max(0, Math.floor(value)) : 1
  emit('update:plan', {
    ...plan.value,
    header_row: plan.value.role === 'skip' ? row : Math.max(1, row),
  })
}
</script>

<template>
  <div class="flex flex-wrap items-end gap-3">
    <UFormField label="Role">
      <div class="flex items-center gap-1">
        <USelect
          :model-value="plan.role"
          :items="roleItems"
          value-key="value"
          class="w-40"
          @update:model-value="setRole"
        >
          <template #item="{ item }">
            <UTooltip :text="item.help" :delay-duration="0">
              <div class="flex w-full items-center justify-between gap-2">
                <span>{{ item.label }}</span>
                <UIcon name="i-lucide-info" class="text-muted size-4 shrink-0" />
              </div>
            </UTooltip>
          </template>
        </USelect>
        <UTooltip :text="ROLE_HELP[plan.role]" :delay-duration="0">
          <UButton
            type="button"
            color="neutral"
            variant="ghost"
            icon="i-lucide-info"
            square
            :aria-label="`About role ${plan.role}`"
          />
        </UTooltip>
      </div>
    </UFormField>

    <UFormField v-if="plan.role === 'continuation'" label="Continuation of">
      <USelect
        :model-value="plan.continuation_of ?? ''"
        :items="otherNames"
        placeholder="Choose the parent sheet"
        class="w-56"
        @update:model-value="setContinuation"
      />
    </UFormField>

    <UFormField label="Header row">
      <UInputNumber
        :model-value="plan.header_row"
        :min="plan.role === 'skip' ? 0 : 1"
        class="w-28"
        @update:model-value="setHeaderRow"
      />
    </UFormField>

    <div class="flex flex-wrap items-center gap-2 pb-2">
      <UBadge :color="sourceColor" variant="subtle" :label="sourceLabel" />

      <UCollapsible v-if="pruned.length" class="inline-flex">
        <UButton
          color="neutral"
          variant="ghost"
          size="xs"
          :label="`${pruned.length} empty ${pruned.length === 1 ? 'column' : 'columns'} hidden`"
          trailing-icon="i-lucide-chevron-down"
        />
        <template #content>
          <ul class="bg-elevated mt-2 space-y-1 rounded-md p-2 text-xs">
            <li v-for="header in pruned" :key="header" class="text-muted">
              {{ header }}
            </li>
          </ul>
        </template>
      </UCollapsible>

      <span v-if="plan.role === 'skip' && plan.skip_reason" class="text-muted text-sm">
        {{ plan.skip_reason }}
      </span>
    </div>
  </div>
</template>
