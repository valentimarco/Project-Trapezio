import { useQueryCache, type EntryKey } from '@pinia/colada'
import { ref, toValue, type MaybeRefOrGetter, type Ref } from 'vue'
import type { Invoice } from '~/types'
import { ApiError } from '~/utils/apiError'
import { qk } from '~/utils/queryKeys'

/**
 * Shared catalog of the invoice editor's cache and network plumbing.
 *
 * Every write replaces the detail cache with the invoice the backend
 * RETURNED, refreshes the narrower list prefix (never the detail prefix,
 * which would refetch the invoice just written) plus the dashboard, and
 * explicitly invalidates the preview key (which lives under the detail key
 * and does not refetch by itself on a setQueryData).
 */
export function useInvoiceWrite(): (invoice: Invoice) => void {
  const queryCache = useQueryCache()

  return (invoice: Invoice) => {
    const id = invoice.id
    queryCache.setQueryData(qk.invoices.one(id) as EntryKey, invoice)
    void queryCache.invalidateQueries({ key: qk.invoices.list as EntryKey })
    void queryCache.invalidateQueries({ key: qk.invoices.home as EntryKey })
    void queryCache.invalidateQueries({ key: qk.invoices.total as EntryKey })
    void queryCache.invalidateQueries({ key: qk.dashboard as EntryKey })
    void queryCache.invalidateQueries({ key: [...qk.invoices.one(id), 'preview'] as EntryKey })
  }
}

/**
 * One failed invoice action: a `wrong_state` refetches the invoice (and
 * tells the user the backend's new status in the invoice's own words), every
 * other error is an error toast with the server's own message (a mock
 * `409 mock_not_scripted` included).
 */
export function useInvoiceActionError(invoiceId: MaybeRefOrGetter<string>): (error: unknown) => void {
  const toast = useToast()
  const queryCache = useQueryCache()

  return (error: unknown) => {
    if (error instanceof ApiError) {
      const { ui } = error
      if (ui.code === 'wrong_state' && ui.status) {
        toast.add({
          title: `This invoice is now ${String(ui.status).replaceAll('_', ' ')}`,
          color: 'warning',
        })
        const id = toValue(invoiceId)
        void queryCache.invalidateQueries({ key: qk.invoices.one(id) as EntryKey })
        void queryCache.invalidateQueries({ key: qk.invoices.list as EntryKey })
        void queryCache.invalidateQueries({ key: qk.invoices.home as EntryKey })
        void queryCache.invalidateQueries({ key: qk.invoices.total as EntryKey })
        void queryCache.invalidateQueries({ key: qk.dashboard as EntryKey })
        return
      }
      toast.add({ title: ui.message, color: 'error' })
      return
    }
    toast.add({ title: 'The request failed', color: 'error' })
  }
}

/** `GET /invoices/{id}/pdf` → blob → object URL → temporary anchor → revoke. */
export function useInvoicePdf(invoiceId: MaybeRefOrGetter<string>): {
  downloading: Ref<boolean>
  download: () => Promise<void>
} {
  const { billing, unwrap } = useApi()
  const toast = useToast()
  const downloading = ref(false)

  async function download(): Promise<void> {
    if (downloading.value) return
    const id = toValue(invoiceId)
    downloading.value = true
    try {
      const blob = await unwrap(billing.GET('/invoices/{id}/pdf', {
        params: { path: { id } },
        parseAs: 'blob',
      })) as Blob
      const url = URL.createObjectURL(blob)
      const anchor = document.createElement('a')
      anchor.href = url
      anchor.download = `invoice-${id}.pdf`
      document.body.appendChild(anchor)
      anchor.click()
      anchor.remove()
      // Some browsers abort a download if its object URL is revoked in the
      // same task as the click; keep it alive briefly.
      setTimeout(() => URL.revokeObjectURL(url), 4000)
    } catch (error) {
      toast.add({
        title: error instanceof ApiError ? error.ui.message : 'The request failed',
        color: 'error',
      })
    } finally {
      downloading.value = false
    }
  }

  return { downloading, download }
}
