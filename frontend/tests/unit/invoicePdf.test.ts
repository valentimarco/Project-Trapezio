import { afterEach, describe, expect, it, vi } from 'vitest'
import { mountSuspended } from '@nuxt/test-utils/runtime'
import { defineComponent, h } from 'vue'
import type { VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { useInvoicePdf } from '../../app/composables/useInvoiceEditor'

/**
 * The PDF download revokes the object URL later (some browsers abort the
 * download if the URL disappears in the same task as the click).
 */

let wrapper: VueWrapper | undefined

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  vi.useRealTimers()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

describe('useInvoicePdf', () => {
  it('revokes the object URL after a 4 s delay, not immediately after the click', async () => {
    setActivePinia(createPinia())
    vi.stubGlobal('fetch', vi.fn(async () => new Response(new Blob(['%PDF']), {
      status: 200,
      headers: { 'content-type': 'application/pdf' },
    })))
    const createObjectURL = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:invoice')
    const revokeObjectURL = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})

    let api!: ReturnType<typeof useInvoicePdf>
    const Comp = defineComponent({
      setup() {
        api = useInvoicePdf('inv-1')
        return () => h('div')
      },
    })
    wrapper = await mountSuspended(Comp)

    vi.useFakeTimers()
    await api.download()
    expect(click).toHaveBeenCalledTimes(1)
    expect(createObjectURL).toHaveBeenCalledTimes(1)
    expect(revokeObjectURL).not.toHaveBeenCalled()

    await vi.advanceTimersByTimeAsync(3999)
    expect(revokeObjectURL).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(1)
    expect(revokeObjectURL).toHaveBeenCalledWith('blob:invoice')
  })
})
