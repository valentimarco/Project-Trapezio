import { describe, expect, it, vi } from 'vitest'
import type { Match, MatchDecisionInput } from '../../app/types'
import { useMatchDecisions } from '../../app/composables/useMatchDecisions'

/**
 * The per-match decision machine: two cards can save at once, one finishing
 * does not clear the other, a duplicate click is refused, and the promise
 * result is what lets the Create form decide whether to close.
 */

function m(id: string): Match {
  return {
    id,
    entity: 'client',
    source_key: 'acme',
    source_display: 'ACME spa',
    variants: ['ACME spa'],
    row_count: 1,
    suggestions: [],
    decision: 'pending',
    matched_id: null,
    merged_into: null,
    attributes: {},
    decided_at: null,
  }
}

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (error: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

describe('useMatchDecisions', () => {
  it('keeps two in-flight decisions independent', async () => {
    const a = deferred<void>()
    const b = deferred<void>()
    const put = vi.fn((input: MatchDecisionInput) => input.match_id === 'A' ? a.promise : b.promise)
    const onSuccess = vi.fn()
    const decisions = useMatchDecisions({ put, onError: vi.fn(), onSuccess })

    const first = decisions.decide(m('A'), { kind: 'link', matchedId: 'E1' })
    const second = decisions.decide(m('B'), { kind: 'link', matchedId: 'E2' })

    expect(decisions.pending.A).toBe('link')
    expect(decisions.pending.B).toBe('link')
    expect(decisions.isPending('A')).toBe(true)
    expect(decisions.isPending('B')).toBe(true)

    a.resolve()
    expect(await first).toEqual({ ok: true })
    expect('A' in decisions.pending).toBe(false)
    expect(decisions.pending.B).toBe('link')
    expect(decisions.isPending('B')).toBe(true)

    b.resolve()
    expect(await second).toEqual({ ok: true })
    expect('B' in decisions.pending).toBe(false)
    expect(onSuccess).toHaveBeenCalledTimes(2)
  })

  it('ignores a second decision on a match that is already saving', async () => {
    const gate = deferred<void>()
    const put = vi.fn(() => gate.promise)
    const onStart = vi.fn()
    const decisions = useMatchDecisions({ put, onStart, onError: vi.fn() })

    const first = decisions.decide(m('A'), { kind: 'link', matchedId: 'E1' })
    const duplicate = await decisions.decide(m('A'), { kind: 'link', matchedId: 'E2' })

    expect(duplicate).toEqual({ ok: false })
    expect(put).toHaveBeenCalledTimes(1)
    expect(onStart).toHaveBeenCalledTimes(1)
    expect(decisions.pending.A).toBe('link')

    gate.resolve()
    expect(await first).toEqual({ ok: true })
  })

  it('a failed decision resolves ok false and clears its own pending state', async () => {
    const gate = deferred<void>()
    const error = new Error('422')
    const onError = vi.fn()
    const decisions = useMatchDecisions({
      put: () => gate.promise,
      onError,
    })

    const result = decisions.decide(m('A'), { kind: 'create', attributes: { fee_percentage: '15.50' } })
    gate.reject(error)

    expect(await result).toEqual({ ok: false })
    expect(onError).toHaveBeenCalledWith(expect.objectContaining({ id: 'A' }), error)
    expect(decisions.isPending('A')).toBe(false)
    expect('A' in decisions.pending).toBe(false)
  })

  it('sends exactly the decision input from the helper', async () => {
    const put = vi.fn().mockResolvedValue(undefined)
    const decisions = useMatchDecisions({ put, onError: vi.fn() })

    await decisions.decide(m('A'), { kind: 'create', attributes: { fee_percentage: '15.50' } }, true)

    expect(put).toHaveBeenCalledWith({
      match_id: 'A',
      decision: 'create',
      attributes: { fee_percentage: '15.50' },
      confirm_leave_created: true,
    })
  })
})
