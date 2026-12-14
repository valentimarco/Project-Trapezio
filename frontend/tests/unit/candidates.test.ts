import { describe, expect, it } from 'vitest'
import { ApiError, toUiError } from '../../app/utils/apiError'
import { editLoadOutcome } from '../../app/utils/candidates'

describe('editLoadOutcome', () => {
  it('a 404 keeps the friendly not-found message and closes the slideover', () => {
    expect(editLoadOutcome(new ApiError(404, toUiError(404, { error: { code: 'not_found', message: 'nope' } })))).toEqual({
      title: 'Candidate not found',
      color: 'error',
      close: true,
    })
  })

  it('another ApiError toasts its message and closes the slideover', () => {
    expect(editLoadOutcome(new ApiError(500, toUiError(500, { error: { code: 'internal', message: 'Server exploded' } })))).toEqual({
      title: 'Server exploded',
      color: 'error',
      close: true,
    })
  })

  it('a non-ApiError still closes and explains the failure', () => {
    expect(editLoadOutcome(new Error('offline'))).toEqual({
      title: 'offline',
      color: 'error',
      close: true,
    })
    expect(editLoadOutcome('weird')).toEqual({
      title: 'The request failed',
      color: 'error',
      close: true,
    })
  })

  it('no error means no action', () => {
    expect(editLoadOutcome(null)).toBeNull()
    expect(editLoadOutcome(undefined)).toBeNull()
  })
})
