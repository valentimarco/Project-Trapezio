<script setup lang="ts">
import { CalendarDate, type DateValue } from '@internationalized/date'
import { shallowReactive } from 'vue'
import type { Invoice, MissingItem } from '~/types'
import { ApiError } from '~/utils/apiError'
import { fromIsoDate, toIsoDate } from '~/utils/entities'
import {
  clientIdFromKey,
  fillPayload,
  invoiceActions,
  missingInputKind,
} from '~/utils/invoice'
import { useInvoiceActionError, useInvoiceWrite } from '~/composables/useInvoiceEditor'

/**
 * "What's missing": one field per fillable missing item, a `client_setup`
 * notice linking to the client's Rules tab, and one Save that sends the
 * whole checklist through `POST /fill`. The form is seeded from the
 * backend's `missing` and re-seeded whenever the returned invoice changes
 * it. Local validation catches bad values before any request; server field
 * errors are mapped back by the item's key.
 */
const props = defineProps<{
  invoice: Invoice
}>()

const { billing, unwrap } = useApi()
const writeInvoice = useInvoiceWrite()
const reportError = useInvoiceActionError(() => props.invoice.id)
const toast = useToast()

const items = computed<MissingItem[]>(() => props.invoice.missing ?? [])
const fillable = computed(() => items.value.filter(item => missingInputKind(item) !== 'none'))
const canFill = computed(() => invoiceActions(props.invoice).fill)

const values = reactive<Record<string, string>>({})
const dates = shallowReactive<Record<string, CalendarDate | null>>({})
const baseline = reactive<Record<string, string>>({})
const errors = ref<Record<string, string>>({})
const formError = ref('')
const saving = ref(false)

const signature = computed(() => `${props.invoice.id}|${items.value
  .map(item => `${item.key}:${item.kind}:${item.input ?? ''}:${item.current_value ?? ''}`)
  .join('|')}`)

function seed(): void {
  const keys = new Set<string>()
  for (const item of items.value) {
    const kind = missingInputKind(item)
    if (kind === 'none') continue
    keys.add(item.key)
    if (kind === 'date') {
      const date = fromIsoDate(item.current_value)
      dates[item.key] = date
      values[item.key] = ''
      baseline[item.key] = toIsoDate(date) ?? ''
    } else {
      values[item.key] = item.current_value ?? ''
      delete dates[item.key]
      baseline[item.key] = item.current_value ?? ''
    }
  }
  for (const key of Object.keys(values)) if (!keys.has(key)) delete values[key]
  for (const key of Object.keys(dates)) if (!keys.has(key)) delete dates[key]
  for (const key of Object.keys(baseline)) if (!keys.has(key)) delete baseline[key]
  errors.value = {}
  formError.value = ''
}

watch(signature, seed, { immediate: true })

function currentText(item: MissingItem): string {
  const kind = missingInputKind(item)
  if (kind === 'date') return toIsoDate(dates[item.key]) ?? ''
  return values[item.key] ?? ''
}

const dirty = computed(() =>
  fillable.value.some(item => currentText(item) !== (baseline[item.key] ?? '')),
)

const hasAnyValue = computed(() =>
  fillable.value.some(item => currentText(item).trim() !== ''),
)

const canSave = computed(() =>
  canFill.value && dirty.value && hasAnyValue.value && !saving.value,
)

function clearFieldError(key: string): void {
  delete errors.value[key]
  formError.value = ''
}

function setValue(key: string, value: string | number): void {
  values[key] = String(value ?? '')
  clearFieldError(key)
}

function intValue(key: string): number | null {
  const raw = values[key] ?? ''
  if (raw.trim() === '') return null
  const n = Number(raw)
  return Number.isFinite(n) && Number.isInteger(n) ? n : null
}

function setInt(key: string, value: number | null | undefined): void {
  values[key] = value === null || value === undefined ? '' : String(value)
  clearFieldError(key)
}

function setDate(key: string, value: DateValue | { start?: DateValue; end?: DateValue } | null | undefined): void {
  const date = value && 'year' in value ? value : null
  dates[key] = date ? new CalendarDate(date.year, date.month, date.day) : null
  clearFieldError(key)
}

function helpFor(item: MissingItem): string | undefined {
  if (item.kind === 'owned_field') return `Saved to the ${item.source?.entity ?? 'record'}`
  if (item.kind === 'invoice_field') return 'Kept on this invoice only'
  return undefined
}

function setupLink(item: MissingItem): string {
  const id = clientIdFromKey(item.key)
  return id ? `/clients/${id}?tab=rules` : '/clients'
}

function rawValues(): Record<string, string> {
  const out: Record<string, string> = {}
  for (const item of fillable.value) {
    const kind = missingInputKind(item)
    out[item.key] = kind === 'date'
      ? (toIsoDate(dates[item.key]) ?? '')
      : (values[item.key] ?? '')
  }
  return out
}

async function save(): Promise<void> {
  if (saving.value || !canFill.value) return
  errors.value = {}
  formError.value = ''

  const payload = fillPayload(items.value, rawValues())
  if ('errors' in payload) {
    errors.value = payload.errors
    return
  }
  if (payload.values.length === 0) return

  saving.value = true
  try {
    const updated = await unwrap(billing.POST('/invoices/{id}/fill', {
      params: { path: { id: props.invoice.id } },
      body: { values: payload.values },
    }))
    writeInvoice(updated)
    toast.add({ title: 'Saved', color: 'success' })
  } catch (err) {
    if (err instanceof ApiError) {
      if (err.status === 400 || err.status === 422) {
        const keys = new Set(fillable.value.map(item => item.key))
        const fieldErrors: Record<string, string> = {}
        const leftovers: string[] = []
        for (const [field, message] of Object.entries(err.ui.fields)) {
          if (keys.has(field)) fieldErrors[field] = message
          else leftovers.push(message)
        }
        if (Object.keys(fieldErrors).length > 0) errors.value = fieldErrors
        if (leftovers.length > 0 || Object.keys(fieldErrors).length === 0) {
          formError.value = leftovers.join(' ') || err.ui.message
        }
      } else {
        reportError(err)
      }
    } else {
      reportError(err)
    }
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <UCard v-if="items.length > 0" title="What's missing">
    <UForm :state="values" class="flex flex-col gap-4" @submit="save">
      <UAlert
        v-if="formError"
        color="error"
        icon="i-lucide-circle-alert"
        :description="formError"
      />

      <template v-for="item in items" :key="item.key">
        <UAlert
          v-if="item.kind === 'client_setup'"
          color="warning"
          :description="item.label"
        >
          <template #actions>
            <ULink :to="setupLink(item)" class="text-sm font-medium underline">
              Set rules
            </ULink>
          </template>
        </UAlert>

        <UFormField
          v-else-if="missingInputKind(item) !== 'none'"
          :label="item.label"
          :name="item.key"
          :help="helpFor(item)"
          :error="errors[item.key]"
          required
        >
          <UInput
            v-if="missingInputKind(item) === 'money' || missingInputKind(item) === 'percent'"
            :model-value="values[item.key] ?? ''"
            inputmode="decimal"
            :placeholder="missingInputKind(item) === 'percent' ? '15,50' : '35000.00'"
            :disabled="!canFill || saving"
            class="w-full"
            @update:model-value="value => setValue(item.key, value)"
          />
          <UInputDate
            v-else-if="missingInputKind(item) === 'date'"
            :model-value="dates[item.key] ?? null"
            :disabled="!canFill || saving"
            class="w-full"
            @update:model-value="value => setDate(item.key, value)"
          />
          <UInput
            v-else-if="missingInputKind(item) === 'email'"
            :model-value="values[item.key] ?? ''"
            type="email"
            :disabled="!canFill || saving"
            class="w-full"
            @update:model-value="value => setValue(item.key, value)"
          />
          <UInputNumber
            v-else-if="missingInputKind(item) === 'int'"
            :model-value="intValue(item.key)"
            :step="1"
            :format-options="{ maximumFractionDigits: 0, useGrouping: false }"
            :disabled="!canFill || saving"
            class="w-full"
            @update:model-value="value => setInt(item.key, value)"
          />
          <UInput
            v-else
            :model-value="values[item.key] ?? ''"
            :disabled="!canFill || saving"
            class="w-full"
            @update:model-value="value => setValue(item.key, value)"
          />
        </UFormField>

        <UAlert
          v-else
          color="warning"
          :description="item.label"
        />
      </template>

      <div v-if="fillable.length > 0" class="flex justify-end">
        <UButton
          type="submit"
          label="Save"
          :loading="saving"
          :disabled="!canSave"
        />
      </div>
    </UForm>
  </UCard>

  <p v-else class="text-sm text-success">
    Nothing is missing
  </p>
</template>
