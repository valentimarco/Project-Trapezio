<script setup lang="ts">
import type { Rule, RuleType, RuleTypeInfo } from '~/types'
import { courtesyEmails, typeLabel } from '~/utils/rules'

type RulePhase = RuleTypeInfo['phase']

/**
 * One rule block (wireframe *Client · rules*): drag handle, title, phase
 * badge, move/remove buttons and the block's small form. It edits the draft
 * rule object in place; the parent owns ordering, validation and saving.
 */

const props = defineProps<{
  rule: Rule
  index: number
  total: number
  info?: RuleTypeInfo
  errors?: Record<string, string>
}>()

const emit = defineEmits<{
  remove: []
  moveUp: []
  moveDown: []
  'drag-start': [event: DragEvent]
  'drag-end': []
}>()

const PHASE_LABELS: Record<RulePhase, string> = {
  before_calculation: 'before calculation',
  calculation: 'calculation',
  before_ready: 'before ready',
  on_send: 'on send',
}

const FALLBACK_PHASE: Record<RuleType, RulePhase> = {
  courtesy_copies: 'on_send',
  require_external_id: 'before_ready',
  payment_terms: 'calculation',
  billing_date: 'before_calculation',
  require_po: 'before_ready',
}

const ANCHOR_ITEMS = [
  { label: 'start date', value: 'start_date' },
  { label: 'signing date', value: 'signed_at' },
]

const DAY_ITEMS = [
  { label: '28', value: 28 },
  { label: '30', value: 30 },
  { label: '31', value: 31 },
]

const title = computed(() => typeLabel(props.rule.type))

const phaseLabel = computed(() => PHASE_LABELS[props.info?.phase ?? FALLBACK_PHASE[props.rule.type]])

const blockError = computed(() => props.errors?._ ?? props.errors?.type ?? '')

const billing = computed(() => (props.rule.type === 'billing_date' ? props.rule : null))
const externalId = computed(() => (props.rule.type === 'require_external_id' ? props.rule : null))
const payment = computed(() => (props.rule.type === 'payment_terms' ? props.rule : null))
const courtesy = computed(() => (props.rule.type === 'courtesy_copies' ? props.rule : null))

const emailInput = ref<string[]>([])
const emailError = ref('')

// Keep the tags input's local draft: a mistyped address stays visible with
// its inline error (the model only ever receives valid addresses). Re-sync
// only when the parent replaces the rule (discard, reseed, reorder).
watch(() => props.rule, (rule) => {
  emailInput.value = rule.type === 'courtesy_copies' ? [...rule.emails] : []
  emailError.value = ''
}, { immediate: true })

function setAnchor(value: unknown): void {
  if (!billing.value) return
  if (value === 'start_date' || value === 'signed_at') billing.value.anchor = value
}

function setOffset(value: unknown): void {
  if (!billing.value) return
  billing.value.offset_days = typeof value === 'number' ? value : Number.NaN
}

function setLabel(value: unknown): void {
  if (externalId.value) externalId.value.label = String(value ?? '')
}

function setKey(value: unknown): void {
  if (externalId.value) externalId.value.key = String(value ?? '')
}

function setDays(value: unknown): void {
  if (!payment.value) return
  const days = typeof value === 'number' ? value : Number(value)
  if (days === 28 || days === 30 || days === 31) payment.value.days = days
}

function setEmails(value: unknown): void {
  if (!courtesy.value) return
  const next = courtesyEmails(value)
  emailInput.value = next.input
  emailError.value = next.error
  courtesy.value.emails = next.valid
}
</script>

<template>
  <UCard>
    <template #header>
      <div class="flex items-center gap-2">
        <span
          draggable="true"
          class="inline-flex cursor-grab items-center p-1 text-muted"
          title="Drag to reorder"
          aria-hidden="true"
          @dragstart="emit('drag-start', $event)"
          @dragend="emit('drag-end')"
        >
          <UIcon name="i-lucide-grip-vertical" />
        </span>
        <h3 class="font-medium">
          {{ title }}
        </h3>
        <UBadge color="neutral" variant="subtle" :label="phaseLabel" />
        <span class="flex-1" />
        <UButton
          icon="i-lucide-arrow-up"
          color="neutral"
          variant="ghost"
          size="xs"
          aria-label="Move block up"
          :disabled="index === 0"
          @click="emit('moveUp')"
        />
        <UButton
          icon="i-lucide-arrow-down"
          color="neutral"
          variant="ghost"
          size="xs"
          aria-label="Move block down"
          :disabled="index === total - 1"
          @click="emit('moveDown')"
        />
        <UButton
          icon="i-lucide-x"
          color="neutral"
          variant="ghost"
          size="xs"
          aria-label="Remove block"
          @click="emit('remove')"
        />
      </div>
    </template>

    <div class="flex flex-col gap-3">
      <UAlert v-if="blockError" color="error" :description="blockError" />

      <div v-if="billing" class="flex flex-wrap items-end gap-3">
        <UFormField label="Anchor date" :error="errors?.anchor">
          <USelect
            :model-value="billing.anchor"
            :items="ANCHOR_ITEMS"
            class="w-44"
            @update:model-value="setAnchor"
          />
        </UFormField>
        <UFormField label="Offset (days)" :error="errors?.offset_days">
          <UInputNumber
            :model-value="billing.offset_days"
            :min="-365"
            :max="365"
            :step="1"
            class="w-32"
            @update:model-value="setOffset"
          />
        </UFormField>
        <p class="pb-2 text-sm text-muted">
          days after (+) / before (−) the anchor date
        </p>
      </div>

      <div v-else-if="externalId" class="flex flex-col gap-2">
        <div class="grid gap-3 sm:grid-cols-2">
          <UFormField label="Label" :error="errors?.label">
            <UInput
              :model-value="externalId.label"
              maxlength="100"
              class="w-full"
              @update:model-value="setLabel"
            />
          </UFormField>
          <UFormField label="Key" :error="errors?.key">
            <UInput
              :model-value="externalId.key"
              placeholder="crm_id"
              class="w-full"
              @update:model-value="setKey"
            />
          </UFormField>
        </div>
        <p class="text-sm text-muted">
          Key: lowercase letters, digits and underscores, starting with a letter.
        </p>
      </div>

      <UFormField v-else-if="payment" label="Payment terms" :error="errors?.days">
        <div class="flex flex-wrap items-center gap-3">
          <UToggleGroup
            :model-value="payment.days"
            :items="DAY_ITEMS"
            @update:model-value="setDays"
          />
          <span class="text-sm text-muted">days after the issue date</span>
        </div>
      </UFormField>

      <UFormField
        v-else-if="courtesy"
        label="Email addresses"
        :error="emailError || errors?.emails"
        help="Press Enter or comma to add each address."
      >
        <UInputTags
          :model-value="emailInput"
          placeholder="name@example.com"
          class="w-full"
          @update:model-value="setEmails"
        />
      </UFormField>

      <p v-else class="text-sm text-muted">
        The invoice needs a PO number before it can be Ready.
      </p>
    </div>
  </UCard>
</template>
