import { describe, expect, it } from 'vitest'
import { toUiError } from '../../app/utils/apiError'

describe('toUiError', () => {
  it('field validation maps to fields', () => {
    const u = toUiError(422, { error: { code: 'validation_failed', message: 'invalid', details: [{ field: 'fee_percentage', rule: 'max', message: 'at most 100' }] } })
    expect(u.fields).toEqual({ fee_percentage: 'at most 100' }); expect(u.list).toEqual([])
  })
  it('gate details map to list', () => {
    expect(toUiError(422, { error: { code: 'validation_failed', message: 'x', details: ['Sheet A: no header row'] } }).list).toEqual(['Sheet A: no header row'])
  })
  it('wrong_state maps to status', () => {
    const u = toUiError(409, { error: { code: 'wrong_state', message: 'x', details: { status: 'diffing' } } })
    expect(u.status).toBe('diffing'); expect(u.message).toBe('This import is now diffing')
  })
  it('in_use maps InUseDetail', () => {
    const u = toUiError(409, { error: { code: 'in_use', message: 'client in use', details: [{ resource: 'placements', count: 12 }] } })
    expect(u.inUse).toEqual([{ resource: 'placements', count: 12 }]); expect(u.list).toEqual([])
  })
  it('plain text body (tus) becomes message', () => {
    expect(toUiError(400, 'ERR_UNSUPPORTED_EXT: save as .xlsx').message).toBe('ERR_UNSUPPORTED_EXT: save as .xlsx')
  })
  it('network failure', () => { expect(toUiError(0, undefined).code).toBe('network') })
})
