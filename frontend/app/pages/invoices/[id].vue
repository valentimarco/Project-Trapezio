<script setup lang="ts">
import { useQuery, useQueryCache, type EntryKey } from '@pinia/colada'
import type { BreadcrumbItem, DropdownMenuItem } from '@nuxt/ui'
import type { Invoice, Settings } from '~/types'
import { ApiError } from '~/utils/apiError'
import { formatDate, formatDateTime, formatMoney } from '~/utils/format'
import {
  deleteConfirmText,
  INVOICE_POLL_INTERVAL_MS,
  invoiceActions,
  pollExpired,
  sendConfirmText,
  shouldPollInvoice,
} from '~/utils/invoice'
import { qk } from '~/utils/queryKeys'
import { statusColor } from '~/utils/statusColor'
import {
  useInvoiceActionError,
  useInvoicePdf,
  useInvoiceWrite,
} from '~/composables/useInvoiceEditor'

/**
 * Invoice editor (wireframe *Invoice · editor*): everything shown (facts,
 * missing items, rule checks, lines, delivery, notes/PO, preview, status)
 * is the backend's response. Every write puts the invoice the backend
 * RETURNED into the cache and refreshes the preview; the page never derives
 * an amount, date, rule result or status.
 */

const route = useRoute()
const id = computed(() => String(route.params.id))

const { billing, unwrap } = useApi()
const queryCache = useQueryCache()
const toast = useToast()
const confirm = useConfirm()

const writeInvoice = useInvoiceWrite()
const reportError = useInvoiceActionError(() => id.value)
const { downloading: pdfDownloading, download: downloadPdf } = useInvoicePdf(() => id.value)
const leaving = ref(false)

const {
  data: invoice,
  error,
  isPending,
  refetch: refetchInvoice,
} = useQuery<Invoice, ApiError>({
  key: () => qk.invoices.one(id.value),
  // While a delete is in flight (and after it succeeds) never refetch the
  // deleted invoice: an SSE invalidation or a stray flush would 404.
  enabled: () => !leaving.value,
  query: () => unwrap(billing.GET('/invoices/{id}', { params: { path: { id: id.value } } })),
})

const { data: settings } = useQuery<Settings, ApiError>({
  key: qk.settings,
  query: () => unwrap(billing.GET('/settings')),
})

const INVOICE_STATUS_LABEL: Record<string, string> = {
  blocked: 'blocked',
  ready_for_review: 'ready',
  issued: 'issued',
  paid: 'paid',
}

const statusLabel = computed(() => {
  const status = invoice.value?.status
  if (!status) return '—'
  return INVOICE_STATUS_LABEL[status] ?? status.replaceAll('_', ' ')
})

const breadcrumb = computed<BreadcrumbItem[]>(() => {
  const current = invoice.value
  const items: BreadcrumbItem[] = [
    { label: 'Invoices', to: '/invoices' },
    { label: current?.client_name ?? 'Invoice' },
  ]
  if (current?.number) items.push({ label: current.number })
  return items
})

const actions = computed(() => (invoice.value ? invoiceActions(invoice.value) : null))
const agencyEmail = computed(() => settings.value?.agency_email ?? '')
const settingsReady = computed(() => settings.value !== undefined)
const needsSettingsEmail = computed(() => settingsReady.value && agencyEmail.value === '')

const sending = ref(false)
const queued = computed(() => invoice.value?.delivery?.status === 'queued')
const sendBusy = computed(() => sending.value || queued.value)
const sendLabel = computed(() => actions.value?.sendLabel ?? 'Send')

// Safety poll for a queued delivery: the SSE event normally finishes it,
// but a dropped stream must not leave the page spinning on "Sending…".
// Every 2 s the detail is refetched until the backend says it is no longer
// queued; after five minutes the poll stops and a muted hint says to reload.
const sendPollExpired = ref(false)
let sendPollTimer: ReturnType<typeof setInterval> | undefined
let sendPollStartedAt = 0

function stopSendPoll(): void {
  if (sendPollTimer) clearInterval(sendPollTimer)
  sendPollTimer = undefined
}

function startSendPoll(): void {
  stopSendPoll()
  sendPollStartedAt = Date.now()
  sendPollExpired.value = false
  sendPollTimer = setInterval(() => {
    if (pollExpired(sendPollStartedAt, Date.now())) {
      stopSendPoll()
      sendPollExpired.value = true
      return
    }
    if (leaving.value) return
    void refetchInvoice()
  }, INVOICE_POLL_INTERVAL_MS)
}

watch([id, () => shouldPollInvoice(invoice.value)], ([nextId, poll], previous) => {
  if (previous && previous[0] !== nextId) {
    stopSendPoll()
    sendPollExpired.value = false
  }
  if (!poll) {
    stopSendPoll()
    sendPollExpired.value = false
    return
  }
  if (!sendPollTimer) startSendPoll()
}, { immediate: true })

onBeforeUnmount(stopSendPoll)

const sendTooltip = computed<string | undefined>(() => {
  const current = actions.value
  if (!current) return undefined
  if (!current.send) return current.sendReason
  if (!settingsReady.value) return 'Loading settings…'
  if (agencyEmail.value === '') return 'Set the agency email in Settings first'
  return undefined
})

const notFound = computed(() => error.value?.status === 404)

const fieldEntries = computed<[string, string][]>(() =>
  Object.entries(invoice.value?.fields ?? {}),
)

const menuItems = computed<DropdownMenuItem[][]>(() => {
  const groups: DropdownMenuItem[][] = [[
    {
      label: 'Download PDF',
      icon: 'i-lucide-download',
      loading: pdfDownloading.value,
      onSelect: () => { void downloadPdf() },
    },
  ]]
  if (actions.value?.delete) {
    groups.push([{
      label: 'Delete',
      icon: 'i-lucide-trash-2',
      color: 'error',
      disabled: leaving.value,
      onSelect: () => { void remove() },
    }])
  }
  return groups
})

async function send(): Promise<void> {
  const current = invoice.value
  const allowed = actions.value
  if (!current || !allowed || !allowed.send || sending.value || !settingsReady.value || agencyEmail.value === '') return
  const confirmed = await confirm({
    title: 'Send this invoice?',
    description: sendConfirmText(settings.value, current),
    confirmLabel: allowed.sendLabel,
  })
  if (!confirmed) return
  sending.value = true
  try {
    const updated = await unwrap(billing.POST('/invoices/{id}/send', {
      params: { path: { id: current.id } },
    }))
    writeInvoice(updated)
    toast.add({ title: 'Sending…', color: 'info' })
  } catch (err) {
    reportError(err)
  } finally {
    sending.value = false
  }
}

const markPaidOpen = ref(false)
const markingUnpaid = ref(false)

async function markUnpaid(): Promise<void> {
  const current = invoice.value
  if (!current || !actions.value?.markUnpaid || markingUnpaid.value) return
  const confirmed = await confirm({
    title: 'Mark this invoice unpaid?',
    description: 'Its status goes back to issued and the paid date is cleared.',
    confirmLabel: 'Mark unpaid',
  })
  if (!confirmed) return
  markingUnpaid.value = true
  try {
    const updated = await unwrap(billing.POST('/invoices/{id}/mark-unpaid', {
      params: { path: { id: current.id } },
    }))
    writeInvoice(updated)
    toast.add({ title: 'Marked unpaid', color: 'success' })
  } catch (err) {
    reportError(err)
  } finally {
    markingUnpaid.value = false
  }
}

async function remove(): Promise<void> {
  const current = invoice.value
  if (!current || leaving.value) return
  const wording = deleteConfirmText()
  const confirmed = await confirm({
    title: 'Delete this invoice?',
    description: wording.replace(/^Delete this invoice\?\s*/, ''),
    confirmLabel: 'Delete',
    danger: true,
  })
  if (!confirmed) return
  // Disable the detail query while the delete request is in flight: the
  // backend announces the deletion with a `changed {invoices}` event whose
  // prefix invalidation would otherwise refetch the invoice and 404.
  leaving.value = true
  try {
    await unwrap(billing.DELETE('/invoices/{id}', { params: { path: { id: current.id } } }))
    toast.add({ title: 'Invoice deleted', color: 'success' })
    void queryCache.invalidateQueries({ key: qk.invoices.list as EntryKey })
    void queryCache.invalidateQueries({ key: qk.invoices.home as EntryKey })
    void queryCache.invalidateQueries({ key: qk.invoices.total as EntryKey })
    void queryCache.invalidateQueries({ key: qk.dashboard as EntryKey })
    // Navigate away first, then drop the detail/preview entries from the
    // cache (never invalidate them: that would refetch the deleted invoice
    // and flash "Invoice not found" on the way out).
    await navigateTo('/invoices')
    queryCache.cancelQueries({ key: qk.invoices.one(current.id) as EntryKey })
    for (const entry of queryCache.getEntries({ key: qk.invoices.one(current.id) as EntryKey })) {
      queryCache.remove(entry)
    }
  } catch (err) {
    leaving.value = false
    reportError(err)
  }
}

function retry(): void {
  void queryCache.invalidateQueries({ key: qk.invoices.one(id.value) as EntryKey })
}
</script>

<template>
  <UDashboardPanel id="invoice">
    <template #header>
      <PageHeader>
        <template #title>
          <div class="flex items-center gap-3">
            <UBreadcrumb :items="breadcrumb" />
            <template v-if="invoice">
              <UBadge :color="statusColor('invoice', invoice.status)" variant="subtle" :label="statusLabel" />
              <UBadge v-if="invoice.overdue" color="error" variant="subtle" label="overdue" />
            </template>
          </div>
        </template>

        <template v-if="invoice && actions" #actions>
          <UDropdownMenu :items="menuItems" :content="{ align: 'end' }">
            <UButton
              color="neutral"
              variant="ghost"
              icon="i-lucide-ellipsis-vertical"
              aria-label="Invoice actions"
            />
          </UDropdownMenu>
        </template>
      </PageHeader>
    </template>

    <template #body>
      <USkeleton v-if="(isPending && !invoice && !error) || leaving" class="h-64 w-full" />

      <UAlert
        v-else-if="error && !notFound"
        color="error"
        icon="i-lucide-circle-alert"
        title="Cannot load the invoice"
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

      <UEmpty
        v-else-if="!invoice"
        icon="i-lucide-receipt"
        title="Invoice not found"
        description="This invoice does not exist or was deleted."
        :actions="[{ label: 'Back to invoices', to: '/invoices', color: 'neutral', variant: 'outline' }]"
      />

      <template v-else>
        <div class="grid items-start gap-4 md:grid-cols-2">
          <div class="flex flex-col gap-4">
            <UCard title="Invoice">
              <dl class="grid grid-cols-[auto_1fr] gap-x-4 gap-y-2 text-sm">
                <dt class="text-muted">
                  Client
                </dt>
                <dd>
                  <ULink :to="`/clients/${invoice.client_id}`" class="font-medium">
                    {{ invoice.client_name ?? '—' }}
                  </ULink>
                </dd>

                <dt class="text-muted">
                  Kind
                </dt>
                <dd>
                  {{ invoice.kind ?? '—' }}
                </dd>

                <dt class="text-muted">
                  Template
                </dt>
                <dd>
                  {{ invoice.template_id ?? '—' }}
                </dd>

                <dt class="text-muted">
                  Billing date
                </dt>
                <dd>
                  {{ formatDate(invoice.billing_date) }}
                </dd>

                <dt class="text-muted">
                  Due date
                </dt>
                <dd>
                  {{ formatDate(invoice.due_date) }}
                </dd>

                <dt class="text-muted">
                  Number
                </dt>
                <dd>
                  {{ invoice.number ?? '—' }}
                </dd>

                <dt class="text-muted">
                  Issued
                </dt>
                <dd>
                  {{ invoice.issued_at ? formatDateTime(invoice.issued_at) : '—' }}
                </dd>

                <dt class="text-muted">
                  Paid
                </dt>
                <dd>
                  {{ formatDate(invoice.paid_at) }}
                </dd>

                <dt class="text-muted">
                  Total
                </dt>
                <dd class="tabular-nums font-medium">
                  {{ formatMoney(invoice.total) }}
                </dd>
              </dl>

              <div v-if="fieldEntries.length > 0" class="mt-4 flex flex-col gap-1">
                <p class="text-sm text-muted">
                  Fields
                </p>
                <dl class="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-sm">
                  <template v-for="[key, value] in fieldEntries" :key="key">
                    <dt class="font-mono text-muted">
                      {{ key }}
                    </dt>
                    <dd>{{ value }}</dd>
                  </template>
                </dl>
              </div>
            </UCard>

            <MissingForm :invoice="invoice" />

            <RuleChecks :checks="invoice.rule_checks ?? []" />

            <LinesCard :invoice="invoice" />

            <DeliveryCard :delivery="invoice.delivery" />

            <NotesPoForm :invoice="invoice" />
          </div>

          <!-- Sticky inside the dashboard panel's scrolling body, below the navbar. -->
          <div class="md:sticky md:top-6 md:h-[calc(100dvh-var(--ui-header-height)-3rem)] md:max-h-[calc(100dvh-var(--ui-header-height)-3rem)]">
            <InvoicePreview :invoice-id="invoice.id">
              <template #actions>
                <span v-if="sendPollExpired" class="text-xs text-muted">
                  Still sending… reload to check
                </span>
                <UTooltip v-if="sendTooltip && needsSettingsEmail">
                  <UButton
                    color="primary"
                    icon="i-lucide-send"
                    :label="sendLabel"
                    :loading="sendBusy"
                    disabled
                  />
                  <template #content>
                    <span>Set the agency email in Settings first </span>
                    <ULink to="/settings" class="underline">
                      Settings
                    </ULink>
                  </template>
                </UTooltip>
                <UTooltip v-else-if="sendTooltip" :text="sendTooltip">
                  <UButton
                    color="primary"
                    icon="i-lucide-send"
                    :label="sendLabel"
                    :loading="sendBusy"
                    disabled
                  />
                </UTooltip>
                <UButton
                  v-else
                  color="primary"
                  icon="i-lucide-send"
                  :label="sendLabel"
                  :loading="sendBusy"
                  :disabled="sendBusy"
                  @click="send"
                />

                <UButton
                  v-if="actions?.markPaid"
                  color="neutral"
                  variant="outline"
                  icon="i-lucide-badge-check"
                  label="Mark paid"
                  @click="markPaidOpen = true"
                />
                <UButton
                  v-if="actions?.markUnpaid"
                  color="neutral"
                  variant="outline"
                  label="Mark unpaid"
                  :loading="markingUnpaid"
                  :disabled="markingUnpaid"
                  @click="markUnpaid"
                />
              </template>
            </InvoicePreview>
          </div>
        </div>

        <MarkPaidModal
          v-model:open="markPaidOpen"
          :invoice-id="invoice.id"
        />
      </template>
    </template>
  </UDashboardPanel>
</template>
