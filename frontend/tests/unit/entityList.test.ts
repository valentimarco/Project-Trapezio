import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { defineComponent, h, nextTick, ref, type Ref } from 'vue'
import { mountSuspended } from '@nuxt/test-utils/runtime'
import type { VueWrapper } from '@vue/test-utils'
import { listParams, useEntityList, type EntityList, type EntityListInitial, type EntityListQuery } from '../../app/composables/useEntityList'

/**
 * The shared list state: one debounced search, one page, one page size, and
 * the extra filters of a page (the clients list's `rules_missing`). The
 * tests run the real Pinia Colada query cache through a mounted harness
 * (the composable's home is a component setup); the fetcher records exactly
 * what the API would be asked for.
 */

async function flushPromises(): Promise<void> {
  for (let round = 0; round < 3; round++) {
    await nextTick()
    for (let i = 0; i < 10; i++) await Promise.resolve()
    await vi.advanceTimersByTimeAsync(0)
  }
  await nextTick()
}

async function flushDebounce(): Promise<void> {
  await nextTick()
  await vi.advanceTimersByTimeAsync(300)
  await flushPromises()
}

let wrappers: VueWrapper[] = []
let keySeq = 0

/** A fresh key per test: mounts share the Nuxt app's query cache. */
function testKey(): string { return `entity-list-${++keySeq}` }

async function makeList<T>(
  key: unknown[],
  fetcher: (q: EntityListQuery) => Promise<{ items: T[]; total: number }>,
  extra?: Ref<Record<string, unknown>>,
  initial?: EntityListInitial,
): Promise<EntityList<T>> {
  let list!: EntityList<T>
  const Comp = defineComponent({
    setup() {
      list = useEntityList(key, fetcher, extra, initial)
      return () => h('div')
    },
  })
  wrappers.push(await mountSuspended(Comp))
  await flushPromises()
  return list
}

beforeEach(() => {
  vi.useFakeTimers()
  setActivePinia(createPinia())
})

afterEach(() => {
  for (const wrapper of wrappers) wrapper.unmount()
  wrappers = []
  vi.useRealTimers()
})

describe('useEntityList', () => {
  it('query params from state', async () => {
    const calls: any[] = []
    const l = await makeList([testKey()], async q => {
      calls.push(q)
      return { items: [], total: 500 }
    }, ref({ rules_missing: true }))
    l.q.value = 'acme'
    await flushDebounce()
    l.page.value = 2
    await flushPromises()
    expect(calls.at(-1)).toEqual({ q: 'acme', limit: 50, offset: 50, rules_missing: true })
  })

  it('search resets page', async () => {
    const l = await makeList([testKey()], async () => ({ items: [], total: 500 }))
    l.page.value = 3
    l.q.value = 'acme'
    await flushDebounce()
    expect(l.page.value).toBe(1)
  })

  it('the page size is 50', async () => {
    const l = await makeList([testKey()], async () => ({ items: [], total: 0 }))
    expect(l.pageSize).toBe(50)
  })

  it('an empty q is omitted and the offset follows the page', async () => {
    const calls: any[] = []
    const l = await makeList([testKey()], async q => {
      calls.push(q)
      return { items: [], total: 500 }
    })
    l.page.value = 3
    await flushPromises()
    expect(calls.at(-1)).toEqual({ limit: 50, offset: 100 })
    expect('q' in calls.at(-1)).toBe(false)
  })

  it('a change of the extra filters resets the page', async () => {
    const calls: any[] = []
    const extra = ref<Record<string, unknown>>({ rules_missing: false })
    const l = await makeList([testKey()], async q => {
      calls.push(q)
      return { items: [], total: 500 }
    }, extra)
    l.page.value = 3
    await flushPromises()
    expect(l.page.value).toBe(3)

    extra.value = { rules_missing: true }
    await flushPromises()
    expect(l.page.value).toBe(1)
    expect(calls.at(-1)).toEqual({ limit: 50, offset: 0, rules_missing: true })
  })

  it('exposes the fetched items and total', async () => {
    const l = await makeList([testKey()], async () => ({ items: [{ id: 'c1' }], total: 1 }))
    expect(l.items.value).toEqual([{ id: 'c1' }])
    expect(l.total.value).toBe(1)
  })

  it('seeds q and page from the URL: the first request is already filtered', async () => {
    const calls: any[] = []
    const l = await makeList([testKey()], async q => {
      calls.push(q)
      return { items: [], total: 500 }
    }, undefined, { q: 'acme', page: 3 })

    expect(calls[0]).toEqual({ q: 'acme', limit: 50, offset: 100 })
    await vi.advanceTimersByTimeAsync(400)
    await flushPromises()
    expect(l.page.value).toBe(3)
    expect(calls.every(call => call.q === 'acme')).toBe(true)
    expect(calls.some(call => !('q' in call))).toBe(false)
  })

  it('setSearch applies q and the page together in exactly one request', async () => {
    const calls: any[] = []
    const l = await makeList([testKey()], async q => {
      calls.push(q)
      return { items: [], total: 500 }
    })
    const before = calls.length

    l.setSearch('x', { immediate: true, page: 2 })
    await flushPromises()

    expect(calls.slice(before)).toEqual([{ q: 'x', limit: 50, offset: 50 }])
    expect(l.page.value).toBe(2)
    expect(l.debouncedQ.value).toBe('x')
  })

  it('setSearch without a page keeps the current page, without a debounce reset', async () => {
    const l = await makeList([testKey()], async () => ({ items: [], total: 500 }), undefined, { page: 3 })
    l.setSearch('x', { immediate: true })
    await flushPromises()
    expect(l.page.value).toBe(3)
    expect(l.debouncedQ.value).toBe('x')
  })

  it('typing still debounces and resets to page 1', async () => {
    const calls: any[] = []
    const l = await makeList([testKey()], async q => {
      calls.push(q)
      return { items: [], total: 500 }
    }, undefined, { page: 3 })
    await flushPromises()
    calls.length = 0

    l.q.value = 'y'
    await nextTick()
    await flushPromises()
    expect(calls).toHaveLength(0)

    await vi.advanceTimersByTimeAsync(300)
    await flushPromises()
    expect(l.page.value).toBe(1)
    expect(calls).toEqual([{ q: 'y', limit: 50, offset: 0 }])
  })

  it('clamps the page after the total shrinks', async () => {
    const total = ref(500)
    const l = await makeList([testKey()], async () => ({ items: [], total: total.value }), undefined, { page: 3 })
    expect(l.page.value).toBe(3)

    total.value = 60
    l.refetch()
    await flushPromises()
    expect(l.page.value).toBe(2)

    total.value = 0
    l.refetch()
    await flushPromises()
    expect(l.page.value).toBe(1)
  })

  it('clamps an initial ?page=99 to the last page after the first response', async () => {
    const calls: any[] = []
    const l = await makeList([testKey()], async q => {
      calls.push(q)
      return { items: [], total: 120 }
    }, undefined, { page: 99 })

    expect(calls[0]).toEqual({ limit: 50, offset: 4900 })
    expect(l.page.value).toBe(3)
  })

  it('does not clamp while the first response is still loading', async () => {
    let resolve!: (value: { items: never[]; total: number }) => void
    const pending = new Promise<{ items: never[]; total: number }>((done) => { resolve = done })
    const l = await makeList([testKey()], () => pending, undefined, { page: 3 })

    expect(l.page.value).toBe(3)

    resolve({ items: [], total: 10 })
    await flushPromises()
    expect(l.page.value).toBe(1)
  })
})

describe('listParams', () => {
  it('keeps the extra filters after limit and offset', () => {
    expect(listParams({ q: 'acme', page: 2, extra: { rules_missing: true } }))
      .toEqual({ q: 'acme', limit: 50, offset: 50, rules_missing: true })
  })

  it('omits an empty or blank q', () => {
    expect(listParams({ q: '', page: 1 })).toEqual({ limit: 50, offset: 0 })
    expect(listParams({ q: '   ', page: 1 })).toEqual({ limit: 50, offset: 0 })
  })

  it('honours a custom page size', () => {
    expect(listParams({ q: undefined, page: 3, pageSize: 20 })).toEqual({ limit: 20, offset: 40 })
  })
})
