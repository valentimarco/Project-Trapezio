import { describe, expect, it, vi } from 'vitest'
import { defineComponent, h, nextTick, ref } from 'vue'
import { mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter, useRoute, useRouter } from 'vue-router'
import { clearedQuery } from '../../app/utils/listQuery'
import { useListRouteSync } from '../../app/composables/useListRouteSync'

async function flush(): Promise<void> {
  for (let round = 0; round < 4; round++) {
    for (let i = 0; i < 12; i++) {
      await Promise.resolve()
      await nextTick()
    }
    await new Promise(resolve => setTimeout(resolve, 0))
  }
}

describe('clearedQuery', () => {
  it('removes every cleared key and keeps unrelated ones', () => {
    expect(clearedQuery(
      { q: 'acme', rules_missing: 'true', page: '3', edit: 'c1', tab: 'all' },
      ['q', 'rules_missing', 'page'],
    )).toEqual({ edit: 'c1', tab: 'all' })
  })
})

describe('useListRouteSync clearFilters with a real memory router', () => {
  it('clients: one click clears q and rules_missing and keeps edit', async () => {
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/', component: {} },
        { path: '/clients', component: {} },
        { path: '/invoices', component: {} },
      ],
    })
    await router.push('/')
    await router.isReady()
    let clear!: () => void
    const Harness = defineComponent({
      setup() {
        const route = useRoute()
        const currentRouter = useRouter()
        const q = ref(typeof route.query.q === 'string' ? route.query.q : '')
        const debouncedQ = ref(q.value)
        const page = ref(1)
        function setSearch(value: string, opts: { immediate?: boolean; page?: number } = {}) {
          q.value = value
          if (opts.page !== undefined) page.value = Math.max(1, opts.page)
          if (opts.immediate) debouncedQ.value = value
        }
        const sync = useListRouteSync({
          route,
          router: currentRouter,
          debouncedQ,
          page,
          setSearch,
          clearKeys: ['rules_missing'],
        })
        clear = sync.clearFilters
        return () => h('div')
      },
    })
    const wrapper = mount(Harness, { global: { plugins: [router] } })
    try {
      await flush()
      await router.push('/clients?q=acme&rules_missing=true&edit=c1')
      await flush()
      clear()
      await flush()
      expect(router.currentRoute.value.query).toEqual({ edit: 'c1' })
      expect(router.currentRoute.value.fullPath).toBe('/clients?edit=c1')
    } finally {
      wrapper.unmount()
    }
  })

  it('clients: a deep link applies q and page whole, and back/forward keeps the pages', async () => {
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/', component: {} },
        { path: '/clients', component: {} },
      ],
    })
    await router.push('/')
    await router.isReady()

    let debouncedQ!: { value: string }
    let page!: { value: number }
    const Harness = defineComponent({
      setup() {
        const route = useRoute()
        const currentRouter = useRouter()
        const q = ref('')
        debouncedQ = ref('')
        page = ref(1)
        function setSearch(value: string, opts: { immediate?: boolean; page?: number } = {}) {
          q.value = value
          if (opts.page !== undefined) page.value = Math.max(1, opts.page)
          if (opts.immediate) debouncedQ.value = value
        }
        useListRouteSync({
          route,
          router: currentRouter,
          debouncedQ,
          page,
          setSearch,
          clearKeys: ['rules_missing'],
        })
        return () => h('div')
      },
    })
    const wrapper = mount(Harness, { global: { plugins: [router] } })
    try {
      await flush()
      await router.push('/clients?q=acme&rules_missing=true&page=3')
      await flush()
      expect(debouncedQ.value).toBe('acme')
      expect(page.value).toBe(3)
      expect(router.currentRoute.value.query).toEqual({ q: 'acme', rules_missing: 'true', page: '3' })

      await router.push('/clients?q=acme&rules_missing=true&page=1')
      await flush()
      expect(page.value).toBe(1)
      await router.push('/clients?q=acme&rules_missing=true&page=2')
      await flush()
      expect(page.value).toBe(2)

      router.back()
      await vi.waitFor(() => expect(router.currentRoute.value.query.page).toBe('1'))
      await flush()
      expect(page.value).toBe(1)
      expect(debouncedQ.value).toBe('acme')

      router.forward()
      await vi.waitFor(() => expect(router.currentRoute.value.query.page).toBe('2'))
      await flush()
      expect(page.value).toBe(2)
      expect(debouncedQ.value).toBe('acme')
    } finally {
      wrapper.unmount()
    }
  })

  it('invoices: one click clears q and every toolbar filter and returns to the all tab', async () => {
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/', component: {} },
        { path: '/clients', component: {} },
        { path: '/invoices', component: {} },
      ],
    })
    await router.push('/')
    await router.isReady()
    let clear!: () => void
    const Harness = defineComponent({
      setup() {
        const route = useRoute()
        const currentRouter = useRouter()
        const q = ref(typeof route.query.q === 'string' ? route.query.q : '')
        const debouncedQ = ref(q.value)
        const page = ref(1)
        function setSearch(value: string, opts: { immediate?: boolean; page?: number } = {}) {
          q.value = value
          if (opts.page !== undefined) page.value = Math.max(1, opts.page)
          if (opts.immediate) debouncedQ.value = value
        }
        const sync = useListRouteSync({
          route,
          router: currentRouter,
          debouncedQ,
          page,
          setSearch,
          clearKeys: ['client_id', 'has_missing', 'delivery_status', 'tab'],
          clearSet: { tab: 'all' },
        })
        clear = sync.clearFilters
        return () => h('div')
      },
    })
    const wrapper = mount(Harness, { global: { plugins: [router] } })
    try {
      await flush()
      await router.push('/invoices?q=acme&tab=blocked&client_id=cl1&has_missing=true&delivery_status=failed&page=2&edit=keep')
      await flush()
      clear()
      await flush()
      expect(router.currentRoute.value.query).toEqual({ tab: 'all', edit: 'keep' })
      expect(router.currentRoute.value.query).not.toHaveProperty('q')
      expect(router.currentRoute.value.query).not.toHaveProperty('client_id')
      expect(router.currentRoute.value.query).not.toHaveProperty('has_missing')
      expect(router.currentRoute.value.query).not.toHaveProperty('delivery_status')
      expect(router.currentRoute.value.query).not.toHaveProperty('page')
    } finally {
      wrapper.unmount()
    }
  })
})
