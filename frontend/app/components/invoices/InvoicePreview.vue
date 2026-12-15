<script setup lang="ts">
import { useQuery, type EntryKey } from '@pinia/colada'
import { ApiError } from '~/utils/apiError'
import { qk } from '~/utils/queryKeys'
import { useInvoicePdf } from '~/composables/useInvoiceEditor'

/**
 * The backend-rendered invoice preview. Its query lives under the invoice's
 * detail key (`['invoices', id, 'preview']`), so an event that invalidates
 * the invoice also refreshes the preview, and every editor write explicitly
 * invalidates it too. The HTML is rendered in a fully sandboxed iframe:
 * the `sandbox=""` attribute forbids scripts, forms, popups and same-origin
 * access.
 */
const props = defineProps<{
  invoiceId: string
}>()

const { billing, unwrap } = useApi()
const { downloading, download } = useInvoicePdf(() => props.invoiceId)

const { data: html, error, isLoading, refetch } = useQuery<string, ApiError>({
  key: () => [...qk.invoices.one(props.invoiceId), 'preview'] as EntryKey,
  query: () => unwrap(billing.GET('/invoices/{id}/preview', {
    params: { path: { id: props.invoiceId } },
    parseAs: 'text',
  })),
})

function retry(): void {
  void refetch()
}
</script>

<template>
  <UCard
    class="flex max-h-full flex-col md:h-full"
    :ui="{ body: 'flex flex-1 min-h-0 flex-col overflow-y-auto' }"
  >
    <template #header>
      <div class="flex flex-wrap items-center justify-between gap-2">
        <span class="font-semibold text-highlighted">Preview</span>
        <div class="flex flex-wrap items-center gap-2">
          <UButton
            color="neutral"
            variant="outline"
            icon="i-lucide-download"
            label="Download PDF"
            :loading="downloading"
            @click="download()"
          />
          <!-- Send and the paid actions: what you do once the preview looks right. -->
          <slot name="actions" />
        </div>
      </div>
    </template>

    <USkeleton v-if="isLoading" class="h-[520px] w-full md:h-auto md:min-h-0 md:flex-1" />

    <UAlert
      v-else-if="error"
      color="error"
      icon="i-lucide-circle-alert"
      title="Cannot load the preview"
      :description="error.ui.message"
    >
      <template #actions>
        <UButton
          color="neutral"
          variant="outline"
          size="xs"
          icon="i-lucide-refresh-cw"
          label="Retry"
          @click="retry"
        />
      </template>
    </UAlert>

    <iframe
      v-else-if="html !== undefined"
      sandbox=""
      :srcdoc="html"
      title="Invoice preview"
      class="h-[520px] w-full rounded-md ring ring-default md:h-auto md:min-h-0 md:flex-1"
    />
  </UCard>
</template>
