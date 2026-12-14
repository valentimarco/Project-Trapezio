<script setup lang="ts">
import type { StepperItem } from '@nuxt/ui'
import type { FlowStep, StepKey, StepState } from '~/utils/stepper'

/**
 * The read-only flow stepper (design, "Imports → Flow"): eleven items with
 * the state icon and colour the design gives each one. Clicking never
 * navigates — the whole stepper is disabled; the state is derived, not
 * chosen.
 */
const props = defineProps<{
  steps: FlowStep[]
}>()

const ICONS: Record<StepState, string> = {
  done: 'i-lucide-check',
  running: 'i-lucide-loader-circle',
  waiting: 'i-lucide-hand',
  stopped: 'i-lucide-x',
  cancelled: 'i-lucide-ban',
  todo: 'i-lucide-circle',
}

/** Per-state circle colours; `!` beats the component's active/completed variants. */
const TRIGGER: Record<StepState, string> = {
  done: 'bg-success! text-inverted!',
  running: 'bg-info! text-inverted!',
  waiting: 'bg-warning! text-inverted!',
  stopped: 'bg-error! text-inverted!',
  cancelled: 'bg-elevated! text-muted!',
  todo: 'bg-elevated! text-muted!',
}

const items = computed<StepperItem[]>(() => props.steps.map(step => ({
  title: step.label,
  description: step.detail,
  value: step.key,
  icon: ICONS[step.state],
  ui: {
    trigger: TRIGGER[step.state],
    icon: step.state === 'running' ? 'animate-spin' : undefined,
    title: step.state === 'stopped' ? 'text-error' : undefined,
  },
})))

const stateByKey = computed<Partial<Record<StepKey, StepState>>>(() =>
  Object.fromEntries(props.steps.map(step => [step.key, step.state])) as Partial<Record<StepKey, StepState>>,
)

function stateOf(value: unknown): StepState {
  return stateByKey.value[value as StepKey] ?? 'todo'
}

/** The step the stepper marks current: the last running/waiting/stopped one. */
const activeIndex = computed(() => {
  for (let i = props.steps.length - 1; i >= 0; i--) {
    const state = props.steps[i]?.state
    if (state === 'running' || state === 'waiting' || state === 'stopped' || state === 'cancelled') return i
  }
  return props.steps.every(step => step.state === 'done') ? Math.max(0, props.steps.length - 1) : 0
})
</script>

<template>
  <UStepper
    :items="items"
    :model-value="activeIndex"
    disabled
    :linear="false"
    class="w-full"
  >
    <template #indicator="{ item }">
      <span class="flex items-center justify-center" :data-step="item?.value" :data-state="stateOf(item?.value)">
        <UIcon
          v-if="item?.icon"
          :name="item.icon"
          :class="stateOf(item?.value) === 'running' ? 'animate-spin' : undefined"
        />
      </span>
    </template>
  </UStepper>
</template>
