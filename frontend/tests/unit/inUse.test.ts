import { describe, expect, it, vi } from 'vitest'
import { ApiError, toUiError } from '../../app/utils/apiError'
import { deleteWithConfirm, inUseText } from '../../app/utils/inUse'
import type { ConfirmOptions } from '../../app/composables/useConfirm'

/**
 * The delete flow: one danger confirmation, then the mutation; a `409
 * in_use` reopens the modal with what still references the record and no
 * button left to confirm; every other failure reaches the caller.
 */

function inUseError(details?: unknown): ApiError {
  return new ApiError(409, toUiError(409, {
    error: {
      code: 'in_use',
      message: 'This client is still referenced',
      ...(details !== undefined ? { details } : {}),
    },
  }))
}

/** A `useConfirm` stand-in: records every call and answers from the queue. */
function fakeConfirm(...answers: boolean[]) {
  const calls: ConfirmOptions[] = []
  const confirm = vi.fn(async (options: ConfirmOptions) => {
    calls.push(options)
    return answers.shift() ?? false
  })
  return { confirm, calls }
}

describe('inUseText', () => {
  it('in use text', () => {
    expect(inUseText([{ resource: 'placements', count: 12 }, { resource: 'invoices', count: 1 }]))
      .toBe('Still used by: 12 placements, 1 invoice')
  })

  it('in use text without details', () => {
    expect(inUseText([])).toBe('Still used by other records')
  })

  it('singularizes every known resource and keeps the plurals', () => {
    expect(inUseText([{ resource: 'subscriptions', count: 1 }])).toBe('Still used by: 1 subscription')
    expect(inUseText([{ resource: 'invoice_charges', count: 1 }])).toBe('Still used by: 1 invoice charge')
    expect(inUseText([{ resource: 'invoice_charges', count: 3 }])).toBe('Still used by: 3 invoice charges')
    expect(inUseText([{ resource: 'clients', count: 1 }])).toBe('Still used by: 1 client')
  })

  it('spaces an unknown resource and strips a trailing s for one', () => {
    expect(inUseText([{ resource: 'widgets', count: 2 }])).toBe('Still used by: 2 widgets')
    expect(inUseText([{ resource: 'widgets', count: 1 }])).toBe('Still used by: 1 widget')
    expect(inUseText([{ resource: 'audit_logs', count: 4 }])).toBe('Still used by: 4 audit logs')
  })
})

describe('deleteWithConfirm', () => {
  it('success → true and run called once', async () => {
    const { confirm } = fakeConfirm(true)
    const run = vi.fn(async () => {})
    await expect(deleteWithConfirm(confirm, { title: 'Delete “Acme”?', run })).resolves.toBe(true)
    expect(run).toHaveBeenCalledTimes(1)
    expect(confirm).toHaveBeenCalledTimes(1)
    expect(confirm).toHaveBeenCalledWith(expect.objectContaining({
      title: 'Delete “Acme”?',
      description: 'This cannot be undone.',
      danger: true,
      confirmLabel: 'Delete',
    }))
  })

  it('cancel → false and run not called', async () => {
    const { confirm } = fakeConfirm(false)
    const run = vi.fn(async () => {})
    await expect(deleteWithConfirm(confirm, { title: 'Delete “Acme”?', description: 'Custom text', run })).resolves.toBe(false)
    expect(run).not.toHaveBeenCalled()
    expect(confirm).toHaveBeenCalledTimes(1)
  })

  it('in_use with details → a second confirm with the entries and their text', async () => {
    const details = [{ resource: 'placements', count: 12 }, { resource: 'invoices', count: 1 }]
    const { confirm, calls } = fakeConfirm(true, false)
    const run = vi.fn(async () => {
      throw inUseError(details)
    })
    await expect(deleteWithConfirm(confirm, { title: 'Delete “Acme”?', run })).resolves.toBe(false)
    expect(run).toHaveBeenCalledTimes(1)
    expect(calls).toHaveLength(2)
    expect(calls[1]).toMatchObject({
      inUse: details,
      description: 'Still used by: 12 placements, 1 invoice',
    })
  })

  it('in_use without details → the server message', async () => {
    const { confirm, calls } = fakeConfirm(true, false)
    const run = vi.fn(async () => {
      throw inUseError()
    })
    await expect(deleteWithConfirm(confirm, { title: 'Delete “Acme”?', run })).resolves.toBe(false)
    expect(calls[1]).toMatchObject({
      inUse: [],
      description: 'This client is still referenced',
    })
  })

  it('another error is rethrown to the caller', async () => {
    const { confirm } = fakeConfirm(true)
    const error = new ApiError(500, toUiError(500, { error: { code: 'internal', message: 'boom' } }))
    const run = vi.fn(async () => {
      throw error
    })
    await expect(deleteWithConfirm(confirm, { title: 'Delete “Acme”?', run })).rejects.toBe(error)
    expect(confirm).toHaveBeenCalledTimes(1)
  })
})
