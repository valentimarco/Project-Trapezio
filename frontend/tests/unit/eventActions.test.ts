import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import {
  createEventActionApplier,
  createInvalidationBatcher,
  fireAndForgetConnect,
} from '../../app/utils/eventActions'
import { useEventsStore } from '../../app/stores/events'
import type { EventAction, GyverEvent } from '../../app/utils/eventRouting'

/**
 * The event plugin's action applier: coalesced invalidations (one flush per
 * microtask for distinct keys), replay frames skip invalidations, patch and
 * toast handling unchanged, and a connect failure is warned once.
 */

function flushMicrotask(): Promise<void> {
  return Promise.resolve()
}

let seq = 0

function failedEvent(id = `0193f000-0000-7000-8000-${(++seq).toString().padStart(12, '0')}`): GyverEvent {
  return {
    type: 'notification',
    id,
    data: {
      id,
      kind: 'failed',
      import_job_id: 'I',
      title: 'Import failed',
      payload: {},
      read_at: null,
      created_at: '2026-12-14T10:00:00Z',
    },
  }
}

describe('createInvalidationBatcher', () => {
  it('100 frames with the same key flush once with that distinct key', async () => {
    const flush = vi.fn()
    const batcher = createInvalidationBatcher(flush)
    for (let i = 0; i < 100; i++) batcher.add(['imports'])
    expect(flush).not.toHaveBeenCalled()
    await flushMicrotask()
    expect(flush).toHaveBeenCalledTimes(1)
    expect(flush).toHaveBeenCalledWith([['imports']])
  })

  it('distinct keys are each flushed once', async () => {
    const flush = vi.fn()
    const batcher = createInvalidationBatcher(flush)
    batcher.add(['imports', 'I'])
    batcher.add(['imports'])
    batcher.add(['imports', 'I'])
    batcher.add(['dashboard'])
    batcher.add(['dashboard'])
    await flushMicrotask()
    expect(flush).toHaveBeenCalledTimes(1)
    expect(flush.mock.calls[0]![0]).toEqual([['imports', 'I'], ['imports'], ['dashboard']])
  })

  it('flushes again on the next microtask', async () => {
    const flush = vi.fn()
    const batcher = createInvalidationBatcher(flush)
    batcher.add(['imports'])
    await flushMicrotask()
    batcher.add(['dashboard'])
    await flushMicrotask()
    expect(flush.mock.calls).toEqual([[[['imports']]], [[['dashboard']]]])
  })
})

describe('createEventActionApplier', () => {
  function fakeDeps() {
    const entries = [{
      key: ['imports', 'I'],
      state: { value: { status: 'success', data: { id: 'I', done_chunks: 0, total_chunks: 0 } } },
    }]
    const invalidateQueries = vi.fn()
    const setQueryData = vi.fn()
    const queryCache = {
      getEntries: vi.fn(() => entries),
      setQueryData,
      invalidateQueries,
    }
    const toast = { add: vi.fn() }
    return { queryCache, toast, invalidateQueries, setQueryData }
  }

  it('coalesces invalidations from many actions into one call per distinct key', async () => {
    const { queryCache, toast, invalidateQueries } = fakeDeps()
    const applier = createEventActionApplier({ queryCache, toast: toast as never })
    for (let i = 0; i < 100; i++) {
      applier.apply([{ invalidate: ['imports', 'I'] }, { invalidate: ['imports'] }])
    }
    await flushMicrotask()
    expect(invalidateQueries).toHaveBeenCalledTimes(2)
    expect(invalidateQueries).toHaveBeenCalledWith({ key: ['imports', 'I'] })
    expect(invalidateQueries).toHaveBeenCalledWith({ key: ['imports'] })
  })

  it('applies patchImport and toast actions unchanged', () => {
    const { queryCache, toast, setQueryData, invalidateQueries } = fakeDeps()
    const applier = createEventActionApplier({ queryCache, toast: toast as never })
    const actions: EventAction[] = [
      { patchImport: { id: 'I', counters: { done_chunks: 2, total_chunks: 4 } } },
      { toast: { title: 'Import failed', color: 'error', to: '/imports/I', actionLabel: 'Open' } },
    ]
    applier.apply(actions)
    expect(setQueryData).toHaveBeenCalledWith(['imports', 'I'], expect.objectContaining({ id: 'I', done_chunks: 2, total_chunks: 4 }))
    expect(toast.add).toHaveBeenCalledWith({
      title: 'Import failed',
      color: 'error',
      actions: [{ label: 'Open', to: '/imports/I' }],
    })
    expect(invalidateQueries).not.toHaveBeenCalled()
  })

  it('drops a toast button that would only reload the page the user is on', () => {
    const { queryCache, toast } = fakeDeps()
    const applier = createEventActionApplier({ queryCache, toast: toast as never, currentPath: () => '/invoices' })
    applier.apply([{ toast: { title: 'Billing run done', color: 'success', to: '/invoices', actionLabel: 'Open' } }])
    expect(toast.add).toHaveBeenCalledWith({ title: 'Billing run done', color: 'success', actions: [] })
  })

  it('keeps the toast button from any other page, and links that carry a query', () => {
    const { queryCache, toast } = fakeDeps()
    const applier = createEventActionApplier({ queryCache, toast: toast as never, currentPath: () => '/' })
    applier.apply([{ toast: { title: 'Billing run done', color: 'success', to: '/invoices', actionLabel: 'Open' } }])
    expect(toast.add).toHaveBeenLastCalledWith({ title: 'Billing run done', color: 'success', actions: [{ label: 'Open', to: '/invoices' }] })
    const onClients = createEventActionApplier({ queryCache, toast: toast as never, currentPath: () => '/clients' })
    onClients.apply([{ toast: { title: '2 new clients', color: 'info', to: '/clients?rules_missing=true', actionLabel: 'Set rules' } }])
    expect(toast.add).toHaveBeenLastCalledWith({ title: '2 new clients', color: 'info', actions: [{ label: 'Set rules', to: '/clients?rules_missing=true' }] })
  })

  it('replay frames cause zero invalidation flushes', async () => {
    const { queryCache, toast, invalidateQueries } = fakeDeps()
    const applier = createEventActionApplier({ queryCache, toast: toast as never })
    applier.apply([{ invalidate: ['imports', 'I'] }, { invalidate: ['imports'] }], { replay: true })
    await flushMicrotask()
    expect(invalidateQueries).not.toHaveBeenCalled()
  })

  it('live frames after replay frames flush normally', async () => {
    const { queryCache, toast, invalidateQueries } = fakeDeps()
    const applier = createEventActionApplier({ queryCache, toast: toast as never })
    applier.apply([{ invalidate: ['imports'] }], { replay: true })
    await flushMicrotask()
    applier.apply([{ invalidate: ['imports'] }], { replay: false })
    await flushMicrotask()
    expect(invalidateQueries).toHaveBeenCalledTimes(1)
    expect(invalidateQueries).toHaveBeenCalledWith({ key: ['imports'] })
  })

  it('an event store stream applies actions end to end with replay vs live', async () => {
    setActivePinia(createPinia())
    const store = useEventsStore()
    store.lastSeenId = '0193f000-0000-7000-8000-000000000005'
    const { queryCache, toast, invalidateQueries, setQueryData } = fakeDeps()
    const applier = createEventActionApplier({ queryCache, toast: toast as never })
    store.onActions((actions, _e, replay) => applier.apply(actions, { replay }))

    store.ingest(failedEvent('0193f000-0000-7000-8000-000000000004')) // replay
    await flushMicrotask()
    expect(invalidateQueries).not.toHaveBeenCalled()
    expect(toast.add).not.toHaveBeenCalled()

    store.ingest(failedEvent('0193f000-0000-7000-8000-000000000006')) // live
    await flushMicrotask()
    expect(invalidateQueries).toHaveBeenCalledWith({ key: ['imports'] })
    expect(toast.add).toHaveBeenCalledWith(expect.objectContaining({ title: 'Import failed', color: 'error' }))

    // progress frames still patch the cache
    store.ingest({ type: 'progress', data: { import_job_id: 'I', counters: { done_chunks: 1, total_chunks: 2 } } })
    expect(setQueryData).toHaveBeenCalledWith(['imports', 'I'], expect.objectContaining({ done_chunks: 1, total_chunks: 2 }))
  })
})

describe('fireAndForgetConnect', () => {
  it('warns once when connect rejects', async () => {
    const warn = vi.fn()
    fireAndForgetConnect(() => Promise.reject(new Error('bad api url')), warn)
    await flushMicrotask()
    await flushMicrotask()
    expect(warn).toHaveBeenCalledTimes(1)
    expect(warn.mock.calls[0]![0]).toContain('bad api url')
  })

  it('warns once when connect throws synchronously', () => {
    const warn = vi.fn()
    fireAndForgetConnect(() => { throw new Error('sync boom') }, warn)
    expect(warn).toHaveBeenCalledTimes(1)
  })
})
