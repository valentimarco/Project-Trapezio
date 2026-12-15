import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mountSuspended } from '@nuxt/test-utils/runtime'
import { createPinia, setActivePinia } from 'pinia'
import type { VueWrapper } from '@vue/test-utils'
import InvoicePreview from '../../app/components/invoices/InvoicePreview.vue'

/**
 * The invoice preview is the backend's HTML rendered in a fully sandboxed
 * iframe (`sandbox=""`): no scripts, forms, popups or same-origin access.
 * `fetch` is stubbed so the real query resolves without a server.
 */

let wrapper: VueWrapper | undefined

beforeEach(() => {
  setActivePinia(createPinia())
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  vi.unstubAllGlobals()
})

describe('InvoicePreview', () => {
  it('preview iframe is fully sandboxed', async () => {
    const html = '<!doctype html><html><body><h2>Invoice v1</h2></body></html>'
    const fetchMock = vi.fn(async () => new Response(html, {
      status: 200,
      headers: { 'content-type': 'text/html; charset=utf-8' },
    }))
    vi.stubGlobal('fetch', fetchMock)

    wrapper = await mountSuspended(InvoicePreview, { props: { invoiceId: 'v1' } })

    await vi.waitFor(() => {
      expect(wrapper!.find('iframe').exists()).toBe(true)
    }, { timeout: 5000 })

    expect(wrapper.find('iframe').attributes('sandbox')).toBe('')
    expect(wrapper.find('iframe').attributes('srcdoc')).toBe(html)
    expect(wrapper.find('iframe').attributes('title')).toBe('Invoice preview')
    expect(fetchMock).toHaveBeenCalled()
    const first = (fetchMock.mock.calls[0] as unknown[])[0] as string | Request
    const url = typeof first === 'string' ? first : first.url
    expect(url).toContain('/invoices/v1/preview')
  })
})
