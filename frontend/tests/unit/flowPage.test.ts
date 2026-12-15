import { describe, expect, it, vi } from 'vitest'
import { mountSuspended } from '@nuxt/test-utils/runtime'
import { defineComponent, h } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { handleActionError, type ActionToast } from '../../app/composables/useActionError'
import { openImportStream, useImportStream } from '../../app/composables/useImportStream'
import { useEventsStore } from '../../app/stores/events'
import { ApiError, toUiError } from '../../app/utils/apiError'
import type { GyverEvent } from '../../app/utils/eventRouting'
import type { WireNotification } from '../../app/utils/notificationKinds'

/**
 * The flow page's action-error contract and the per-import SSE seam.
 *
 * `handleActionError` is exercised through its injected deps (the pure form
 * Tasks 10-12 will wrap with `useActionError`), and `openImportStream` with
 * a fake `EventSource`: its frame handling is the same parser the global
 * stream uses, so malformed and foreign frames are ignored without throwing.
 */

function mockToast() {
  return { add: vi.fn<(o: ActionToast) => void>() }
}

function spyQueryCache() {
  return { invalidateQueries: vi.fn<(o: { key: unknown[] }) => unknown>() }
}

let seq = 0

function notification(kind: WireNotification['kind'], importId: string | null, payload: Record<string, unknown> = {}): WireNotification {
  const id = `0193f000-0000-7000-8000-${(++seq).toString().padStart(12, '0')}`
  return { id, kind, import_job_id: importId, title: 't', payload, read_at: null, created_at: '2026-12-14T10:00:00Z' }
}

describe('handleActionError', () => {
  it('wrongState triggers refetch', async () => {
    const toast = mockToast(); const cache = spyQueryCache()
    handleActionError(new ApiError(409, toUiError(409, { error: { code: 'wrong_state', message: 'x', details: { status: 'splitting' } } })), 'I1', { toast, cache })
    expect(toast.add).toHaveBeenCalledWith(expect.objectContaining({ title: 'This import is now splitting', color: 'warning' }))
    expect(cache.invalidateQueries).toHaveBeenCalledWith({ key: ['imports', 'I1'] })
  })

  it('other errors toast the message without refetch', async () => {
    const toast = mockToast(); const cache = spyQueryCache()
    handleActionError(new ApiError(500, toUiError(500, { error: { code: 'internal', message: 'internal error' } })), 'I1', { toast, cache })
    expect(toast.add).toHaveBeenCalledWith(expect.objectContaining({ title: 'internal error', color: 'error' })); expect(cache.invalidateQueries).not.toHaveBeenCalled()
  })

  it('a non-ApiError toasts its message without refetch', () => {
    const toast = mockToast(); const cache = spyQueryCache()
    handleActionError(new Error('boom'), 'I1', { toast, cache })
    expect(toast.add).toHaveBeenCalledWith(expect.objectContaining({ title: 'boom', color: 'error' }))
    expect(cache.invalidateQueries).not.toHaveBeenCalled()
  })

  it('an unknown thrown value falls back to a generic message', () => {
    const toast = mockToast(); const cache = spyQueryCache()
    handleActionError('nope', 'I1', { toast, cache })
    expect(toast.add).toHaveBeenCalledWith(expect.objectContaining({ title: 'Something went wrong', color: 'error' }))
    expect(cache.invalidateQueries).not.toHaveBeenCalled()
  })
})

type Frame = { data: string; lastEventId?: string }

/** EventSource stand-in: listeners, `close`, and `emit(type, frame)`. */
function fakeEventSource() {
  const listeners: Record<string, (ev: Frame) => void> = {}
  const source = {
    close: vi.fn(),
    addEventListener: (type: string, fn: (ev: Frame) => void) => { listeners[type] = fn },
    emit: (type: string, ev: Frame) => { listeners[type]?.(ev) },
  }
  return { source: source as unknown as EventSource & { emit: typeof source.emit }, raw: source }
}

describe('openImportStream', () => {
  it('opens the per-import URL and ingests its valid frames', () => {
    const seen: GyverEvent[] = []
    const { source, raw } = fakeEventSource()
    const factory = vi.fn(() => source)

    openImportStream('http://api/events/jobs/I1', 'I1', e => seen.push(e), factory)
    expect(factory).toHaveBeenCalledWith('http://api/events/jobs/I1')

    const n = notification('gyver_stage', 'I1', { import_job_id: 'I1', stage: 'split', phase: 'started' })
    raw.emit('notification', { data: JSON.stringify(n), lastEventId: n.id })
    raw.emit('progress', { data: JSON.stringify({ import_job_id: 'I1', counters: { done_chunks: 2, total_chunks: 4 } }) })
    raw.emit('changed', { data: JSON.stringify({ resource: 'dashboard' }) })

    expect(seen).toHaveLength(3)
    expect(seen[0]).toMatchObject({ type: 'notification', id: n.id, data: { kind: 'gyver_stage' } })
    expect(seen[1]).toEqual({ type: 'progress', data: { import_job_id: 'I1', counters: { done_chunks: 2, total_chunks: 4 } } })
    expect(seen[2]).toEqual({ type: 'changed', data: { resource: 'dashboard' } })
  })

  it('ignores malformed frames and frames for another import', () => {
    const seen: GyverEvent[] = []
    const { source, raw } = fakeEventSource()
    openImportStream('http://api/events/jobs/I1', 'I1', e => seen.push(e), () => source)

    raw.emit('notification', { data: 'not json' })
    raw.emit('progress', { data: '{"counters":{}}' })
    raw.emit('notification', { data: JSON.stringify(notification('gyver_stage', 'OTHER', { import_job_id: 'OTHER', stage: 'split', phase: 'started' })) })
    raw.emit('progress', { data: JSON.stringify({ import_job_id: 'OTHER', counters: { done_chunks: 1, total_chunks: 2 } }) })

    expect(seen).toHaveLength(0)
  })

  it('closes the source through the returned handle', () => {
    const { source, raw } = fakeEventSource()
    const handle = openImportStream('http://api/events/jobs/I1', 'I1', () => {}, () => source)
    handle.close()
    expect(raw.close).toHaveBeenCalledTimes(1)
  })
})

describe('useImportStream', () => {
  it('feeds every frame to the store with { history: true } and closes on unmount', async () => {
    setActivePinia(createPinia())
    const { source, raw } = fakeEventSource()
    vi.stubGlobal('EventSource', function EventSourceFake() { return source })

    const seen: GyverEvent[] = []
    let opts: unknown
    const Comp = defineComponent({
      setup() {
        const store = useEventsStore()
        const original = store.ingest
        store.ingest = ((event, options) => {
          seen.push(event)
          opts = options
          return original(event, options)
        }) as typeof store.ingest
        useImportStream('I1')
        return () => h('div')
      },
    })

    const wrapper = await mountSuspended(Comp)
    try {
      raw.emit('progress', { data: JSON.stringify({ import_job_id: 'I1', counters: { done_chunks: 1, total_chunks: 2 } }) })
      expect(seen).toEqual([{ type: 'progress', data: { import_job_id: 'I1', counters: { done_chunks: 1, total_chunks: 2 } } }])
      expect(opts).toEqual({ history: true })
    } finally {
      wrapper.unmount()
      vi.unstubAllGlobals()
    }
    expect(raw.close).toHaveBeenCalledTimes(1)
  })
})
