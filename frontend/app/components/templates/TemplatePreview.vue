<script setup lang="ts">
import { useQuery } from '@pinia/colada'
import type { Invoice, TemplateField } from '~/types'
import { ApiError } from '~/utils/apiError'
import { qk } from '~/utils/queryKeys'

/**
 * The template's live preview, under the editor: the current unsaved body is
 * rendered by the server (`POST /invoice-templates/preview`) with the chosen
 * invoice's data or with sample values, and re-rendered a moment after every
 * edit. Open by default; the header folds it away. The HTML is shown in a
 * fully sandboxed iframe (`sandbox=""`).
 */
const props = defineProps<{
  /** The serialized body (bare `data-field` markers) as it is right now. */
  body: string
  fields: TemplateField[]
}>()

const open = defineModel<boolean>('open', { default: true })

const { billing, unwrap } = useApi()

const { data: invoicesData, isPending: invoicesPending } = useQuery<{ items: Invoice[]; total: number }, ApiError>({
  key: [...qk.invoices.all, 'template-preview-picker'],
  query: () => unwrap(billing.GET('/invoices', { params: { query: { limit: 50 } } })),
})

const SAMPLE = 'sample'

const invoiceItems = computed(() => [
  { label: 'Sample data', value: SAMPLE },
  ...(invoicesData.value?.items ?? []).map(invoice => ({
    label: `${invoice.client_name ?? '—'} · ${invoice.number ?? 'draft'}`,
    value: invoice.id,
  })),
])

const selected = ref(SAMPLE)
const html = ref<string | undefined>(undefined)
const loading = ref(false)
const error = ref('')
let requestId = 0

async function load(): Promise<void> {
  const current = ++requestId
  loading.value = true
  error.value = ''
  try {
    const request: { body_html: string; fields: TemplateField[]; invoice_id?: string } = {
      body_html: props.body,
      fields: props.fields.map(field => ({ ...field })),
    }
    if (selected.value && selected.value !== SAMPLE) request.invoice_id = selected.value
    const response = await unwrap(billing.POST('/invoice-templates/preview', { body: request }))
    if (current !== requestId) return
    html.value = response.html
  } catch (err) {
    if (current !== requestId) return
    error.value = err instanceof ApiError ? err.ui.message : 'The request failed'
  } finally {
    if (current === requestId) loading.value = false
  }
}

// Render when it opens and when the data source changes; while it is open,
// re-render shortly after every edit so the preview follows the text.
let timer: ReturnType<typeof setTimeout> | undefined

watch([open, selected], ([isOpen]) => {
  if (timer) clearTimeout(timer)
  if (isOpen) void load()
}, { immediate: true })

watch([() => props.body, () => props.fields], () => {
  if (!open.value) return
  if (timer) clearTimeout(timer)
  timer = setTimeout(() => {
    timer = undefined
    void load()
  }, 600)
}, { deep: true })

onBeforeUnmount(() => {
  if (timer) clearTimeout(timer)
  requestId++
})
</script>

<template>
  <UCard :ui="{ header: 'p-0 sm:p-0', body: open ? '' : 'hidden' }">
    <template #header>
      <button
        type="button"
        class="flex w-full cursor-pointer items-center justify-between gap-3 px-4 py-3 text-start sm:px-6"
        :aria-expanded="open"
        @click="open = !open"
      >
        <span class="flex items-center gap-2">
          <UIcon name="i-lucide-eye" class="size-4 text-muted" />
          <span class="font-semibold text-highlighted">Preview</span>
          <span class="text-sm text-muted">{{ open ? 'updates as you type' : 'hidden' }}</span>
        </span>
        <UIcon
          name="i-lucide-chevron-down"
          class="size-5 text-muted transition-transform"
          :class="open ? 'rotate-180' : ''"
        />
      </button>
    </template>

    <div class="flex flex-col gap-3">
      <div class="flex flex-wrap items-center gap-2">
        <USelectMenu
          v-model="selected"
          :items="invoiceItems"
          value-key="value"
          :loading="invoicesPending"
          placeholder="Sample data"
          aria-label="Preview with"
          class="w-72"
        />
        <UButton
          color="neutral"
          variant="outline"
          icon="i-lucide-refresh-cw"
          label="Refresh"
          :loading="loading"
          @click="load"
        />
        <span class="text-xs text-muted">Rendered by the server, with the selected invoice or sample data.</span>
      </div>

      <UAlert
        v-if="error"
        color="error"
        icon="i-lucide-circle-alert"
        title="Cannot render the preview"
        :description="error"
      />

      <USkeleton v-else-if="loading && html === undefined" class="h-[520px] w-full" />

      <iframe
        v-else-if="html !== undefined"
        sandbox=""
        :srcdoc="html"
        title="Template preview"
        class="h-[520px] w-full rounded-md bg-white ring ring-default"
      />
    </div>
  </UCard>
</template>
