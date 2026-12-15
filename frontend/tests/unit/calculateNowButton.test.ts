import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mountSuspended } from '@nuxt/test-utils/runtime'
import { defineComponent, h } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import type { VueWrapper } from '@vue/test-utils'
import { UApp } from '#components'
import CalculateNowButton from '../../app/components/invoices/CalculateNowButton.vue'

/**
 * The calculate button has two shapes with the same behaviour: the inline
 * labelled button (home, empty state) and the invoices list's floating
 * bubble, which is icon-only and named by its accessible label.
 */

let wrapper: VueWrapper | undefined

beforeEach(() => {
  setActivePinia(createPinia())
  vi.stubGlobal('fetch', vi.fn(async () => new Response(
    JSON.stringify({ items: [], total: 0 }),
    { status: 200, headers: { 'content-type': 'application/json' } },
  )))
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  vi.unstubAllGlobals()
})

describe('CalculateNowButton', () => {
  it('renders the inline labelled button by default', async () => {
    wrapper = await mountSuspended(CalculateNowButton)

    await vi.waitFor(() => {
      expect(wrapper!.find('button').exists()).toBe(true)
    })

    expect(wrapper.find('button').text()).toContain('Calculate now')
  })

  it('renders the floating bubble with an accessible label', async () => {
    // Tooltips need UApp's TooltipProvider, which the real app wraps the
    // pages in.
    const Comp = defineComponent({
      setup() {
        return () => h(UApp, null, {
          default: () => h(CalculateNowButton, { variant: 'bubble' }),
        })
      },
    })
    wrapper = await mountSuspended(Comp)

    await vi.waitFor(() => {
      expect(wrapper!.find('button').exists()).toBe(true)
    })

    const button = wrapper.find('button')
    expect(button.attributes('aria-label')).toBe('Calculate invoices now')
    expect(button.text()).not.toContain('Calculate now')
    expect(button.classes()).toEqual(expect.arrayContaining(['fixed', 'rounded-full']))
  })
})
