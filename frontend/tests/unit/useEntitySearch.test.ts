import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useEntitySearch, type EntitySearchItem } from '../../app/composables/useEntitySearch'

/**
 * The lazy latest-only picker search: nothing on setup, one debounced run per
 * input, stale replies dropped, and a failure kept as state instead of an
 * unhandled rejection or a toast.
 */

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (error: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

async function flush(times = 12): Promise<void> {
  for (let i = 0; i < times; i++) await Promise.resolve()
}

beforeEach(() => {
  vi.useFakeTimers()
})

afterEach(() => {
  vi.useRealTimers()
})

describe('useEntitySearch', () => {
  it('makes no request on setup', async () => {
    const search = vi.fn().mockResolvedValue([])
    useEntitySearch({ search })

    await vi.advanceTimersByTimeAsync(2000)

    expect(search).not.toHaveBeenCalled()
  })

  it('makes one request after the 300 ms debounce of user input', async () => {
    const search = vi.fn().mockResolvedValue([{ label: 'Acme S.p.A.', value: 'E1' }])
    const picker = useEntitySearch({ search })

    picker.onSearch('ac')
    await vi.advanceTimersByTimeAsync(299)
    expect(search).not.toHaveBeenCalled()

    await vi.advanceTimersByTimeAsync(1)
    await flush()

    expect(search).toHaveBeenCalledTimes(1)
    expect(search).toHaveBeenCalledWith('ac')
    expect(picker.items.value).toEqual([{ label: 'Acme S.p.A.', value: 'E1' }])
    expect(picker.error.value).toBeNull()
  })

  it('debounces two quick inputs into one request for the last term', async () => {
    const search = vi.fn().mockResolvedValue([])
    const picker = useEntitySearch({ search })

    picker.onSearch('a')
    await vi.advanceTimersByTimeAsync(100)
    picker.onSearch('ac')
    await vi.advanceTimersByTimeAsync(300)
    await flush()

    expect(search).toHaveBeenCalledTimes(1)
    expect(search).toHaveBeenCalledWith('ac')
  })

  it('ignores an older slow reply that arrives after a newer one', async () => {
    const slow = deferred<EntitySearchItem[]>()
    const fast = deferred<EntitySearchItem[]>()
    const search = vi.fn()
      .mockReturnValueOnce(slow.promise)
      .mockReturnValueOnce(fast.promise)
    const picker = useEntitySearch({ search })

    picker.onSearch('a')
    await vi.advanceTimersByTimeAsync(300)
    picker.onSearch('ab')
    await vi.advanceTimersByTimeAsync(300)

    expect(search).toHaveBeenCalledTimes(2)

    fast.resolve([{ label: 'New', value: '2' }])
    await flush()
    expect(picker.items.value).toEqual([{ label: 'New', value: '2' }])

    slow.resolve([{ label: 'Old', value: '1' }])
    await flush()
    expect(picker.items.value).toEqual([{ label: 'New', value: '2' }])
    expect(picker.loading.value).toBe(false)
  })

  it('sets an inline error instead of throwing', async () => {
    const search = vi.fn().mockRejectedValueOnce(new Error('boom'))
    const picker = useEntitySearch({ search })

    picker.onSearch('x')
    await vi.advanceTimersByTimeAsync(300)
    await flush()

    expect(picker.error.value).toBe('boom')
    expect(picker.loading.value).toBe(false)
  })

  it('reads the API error message when there is one', async () => {
    const search = vi.fn().mockRejectedValueOnce({ ui: { message: 'Cannot reach the server' } })
    const picker = useEntitySearch({ search })

    picker.onSearch('x')
    await vi.advanceTimersByTimeAsync(300)
    await flush()

    expect(picker.error.value).toBe('Cannot reach the server')
  })

  it('dispose cancels a scheduled request', async () => {
    const search = vi.fn().mockResolvedValue([])
    const picker = useEntitySearch({ search })

    picker.onSearch('a')
    picker.dispose()
    await vi.advanceTimersByTimeAsync(1000)

    expect(search).not.toHaveBeenCalled()
  })
})
