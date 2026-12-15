import { describe, expect, it } from 'vitest'
import { validatePlacementForm } from '../../app/utils/placement'

const valid = {
  client_id: 'c1',
  candidate_id: 'p1',
  account_manager_id: 'a1',
  role: 'Backend developer',
  signed_at: '2026-03-01',
  ral: '45000.00',
}

describe('validatePlacementForm', () => {
  it('accepts a complete form and optional empty fields', () => {
    expect(validatePlacementForm(valid)).toEqual({})
    expect(validatePlacementForm({ ...valid, start_date: '', end_date: '', fee_percentage: '' })).toEqual({})
  })

  it('requires client, candidate, account manager, role and signed date', () => {
    const errors = validatePlacementForm({ ral: '10' })
    expect(Object.keys(errors).sort()).toEqual(['account_manager_id', 'candidate_id', 'client_id', 'role', 'signed_at'])
  })

  it('requires a role of at most 200 characters, ignoring surrounding spaces', () => {
    expect(validatePlacementForm({ ...valid, role: '   ' }).role).toBeDefined()
    expect(validatePlacementForm({ ...valid, role: 'x'.repeat(201) }).role).toBeDefined()
    expect(validatePlacementForm({ ...valid, role: ` ${'x'.repeat(200)} ` }).role).toBeUndefined()
  })

  it('requires a RAL greater than 0', () => {
    expect(validatePlacementForm({ ...valid, ral: '' }).ral).toBeDefined()
    expect(validatePlacementForm({ ...valid, ral: '0' }).ral).toBe('RAL must be greater than 0')
    expect(validatePlacementForm({ ...valid, ral: '0.00' }).ral).toBe('RAL must be greater than 0')
    expect(validatePlacementForm({ ...valid, ral: '-5' }).ral).toBeDefined()
    expect(validatePlacementForm({ ...valid, ral: 'abc' }).ral).toBeDefined()
    expect(validatePlacementForm({ ...valid, ral: '0.01' }).ral).toBeUndefined()
    expect(validatePlacementForm({ ...valid, ral: '35.000,50' }).ral).toBeUndefined()
  })

  it('checks dates and the order of start and end', () => {
    expect(validatePlacementForm({ ...valid, signed_at: '2026-13-01' }).signed_at).toBeDefined()
    expect(validatePlacementForm({ ...valid, start_date: '2026-05-01', end_date: '2026-04-01' }).end_date).toBeDefined()
    expect(validatePlacementForm({ ...valid, start_date: '2026-05-01', end_date: '2026-05-01' }).end_date).toBeUndefined()
  })

  it('keeps the optional fee percentage between 0 and 100', () => {
    expect(validatePlacementForm({ ...valid, fee_percentage: '100' }).fee_percentage).toBeUndefined()
    expect(validatePlacementForm({ ...valid, fee_percentage: '100.01' }).fee_percentage).toBeDefined()
    expect(validatePlacementForm({ ...valid, fee_percentage: '-1' }).fee_percentage).toBeDefined()
  })
})
