<script setup lang="ts">
import { useQuery } from '@pinia/colada'
import type { Invoice, TemplateField } from '~/types'
import { ApiError } from '~/utils/apiError'
import { qk } from '~/utils/queryKeys'

/**
 * "Preview with data": renders the current unsaved template body with the
 * backend (`POST /invoice-templates/preview`) either with a chosen invoice's
 * data or with the catalogue's sample values. The returned HTML is shown in
 * a fully sandboxed iframe (`sandbox=""`).
 */
const props = defineProps<{
  getBody: () => string
  fields: TemplateField[]
}>()

const open = defineModel<boolean>('open', { default: false })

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
    const body: { body_html: string; fields: TemplateField[]; invoice_id?: string } = {
      body_html: props.getBody(),
      fields: props.fields.map(field => ({ ...field })),
    }
    if (selected.value && selected.value !== SAMPLE) body.invoice_id = selected.value
    const response = await unwrap(billing.POST('/invoice-templates/preview', { body }))
    if (current !== requestId) return
    html.value = response.html
  } catch (err) {
    if (current !== requestId) return
    error.value = err instanceof ApiError ? err.ui.message : 'The request failed'
  } finally {
    if (current === requestId) loading.value = false
  }
}

watch([open, selected], ([isOpen]) => {
  if (isOpen) void load()
}, { immediate: true })
</script>

<template>
  <USlideover
    v-model:open="open"
    title="Preview with data"
    description="Rendered by the server, with the selected invoice or with sample data."
  >
    <template #body>
      <div class="flex flex-col gap-3">
        <div class="flex items-end gap-2">
          <UFormField label="Invoice" class="flex-1">
            <USelectMenu
              v-model="selected"
              :items="invoiceItems"
              value-key="value"
              :loading="invoicesPending"
              placeholder="Sample data"
              class="w-full"
            />
          </UFormField>
          <UButton
            color="neutral"
            variant="outline"
            icon="i-lucide-refresh-cw"
            label="Refresh"
            :loading="loading"
            @click="load"
          />
        </div>

        <p class="text-xs text-muted">
          Rendered by the server
        </p>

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
          class="w-full h-[520px] rounded-md ring ring-default"
        />

        <UEmpty
          v-else
          icon="i-lucide-eye"
          title="No preview yet"
          description="Choose an invoice or Sample data and press Refresh."
        />
      </div>
    </template>
  </USlideover>
</template>
