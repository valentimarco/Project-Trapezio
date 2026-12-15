import { describe, expect, it } from 'vitest'
import { CalendarDate } from '@internationalized/date'
import { candidateInput, clientPutBody, fromIsoDate, rulesState, toIsoDate } from '../../app/utils/entities'
import type { Client } from '../../app/types'

/**
 * The entity write bodies: a PUT replaces every editable field, so the
 * helpers must produce exactly the contract keys and nothing from the
 * decorated read shape. Dates cross the UInputDate boundary as calendar
 * dates, never as a locale string that could shift a day.
 */

function client(overrides: Partial<Client> = {}): Client {
  return {
    id: 'c1',
    name: 'Acme S.p.A.',
    fee_percentage: '15.00',
    billing_config: { courtesy_emails: ['a@acme.test'], requires_po: true },
    rules_configured: true,
    template_id: 't1',
    created_by_import_id: 'i1',
    created_at: '2026-11-01T09:00:00Z',
    updated_at: '2026-11-02T09:00:00Z',
    ...overrides,
  }
}

describe('clientPutBody', () => {
  it('sends exactly name, fee_percentage and the untouched billing_config', () => {
    const current = client()
    const body = clientPutBody(current, { name: '  Acme S.p.A.  ', fee_percentage: '15.50' })
    expect(Object.keys(body).sort()).toEqual(['billing_config', 'fee_percentage', 'name'])
    expect(body).toEqual({
      name: 'Acme S.p.A.',
      fee_percentage: '15.50',
      billing_config: { courtesy_emails: ['a@acme.test'], requires_po: true },
    })
    expect(body.billing_config).toBe(current.billing_config)
    expect('rules_configured' in body).toBe(false)
    expect('template_id' in body).toBe(false)
    expect('created_by_import_id' in body).toBe(false)
    expect('id' in body).toBe(false)
    expect('created_at' in body).toBe(false)
    expect('updated_at' in body).toBe(false)
  })
})

describe('rulesState', () => {
  it('reads true, false and the absent field the real backend sends', () => {
    expect(rulesState({ rules_configured: true })).toBe('configured')
    expect(rulesState({ rules_configured: false })).toBe('missing')
    expect(rulesState({} as never)).toBe('unknown')
  })
})

describe('toIsoDate', () => {
  it('turns a calendar date into YYYY-MM-DD', () => {
    expect(toIsoDate(new CalendarDate(1990, 4, 2))).toBe('1990-04-02')
    expect(toIsoDate(new CalendarDate(2026, 12, 31))).toBe('2026-12-31')
  })

  it('null stays null', () => {
    expect(toIsoDate(null)).toBeNull()
    expect(toIsoDate(undefined)).toBeNull()
  })

  it('an impossible calendar day is null', () => {
    expect(toIsoDate({ year: 2026, month: 2, day: 30 } as never)).toBeNull()
    expect(toIsoDate({ year: 2026, month: 13, day: 1 } as never)).toBeNull()
  })
})

describe('fromIsoDate', () => {
  it('turns YYYY-MM-DD into a calendar date', () => {
    const date = fromIsoDate('1990-04-02')
    expect(date).toBeInstanceOf(CalendarDate)
    expect(date?.toString()).toBe('1990-04-02')
  })

  it('an invalid or missing date is null', () => {
    expect(fromIsoDate(null)).toBeNull()
    expect(fromIsoDate(undefined)).toBeNull()
    expect(fromIsoDate('')).toBeNull()
    expect(fromIsoDate('1990-4-2')).toBeNull()
    expect(fromIsoDate('2026-02-30')).toBeNull()
  })
})

describe('candidateInput', () => {
  it('trims, turns empty optional fields into null and keeps the name strings', () => {
    const body = candidateInput({
      first_name: '  Mario ',
      last_name: ' Rossi  ',
      birth_date: new CalendarDate(1990, 4, 2),
      nationality: '  ',
      main_role: '',
    })
    expect(Object.keys(body).sort()).toEqual(['birth_date', 'first_name', 'last_name', 'main_role', 'nationality'])
    expect(body).toEqual({
      first_name: 'Mario',
      last_name: 'Rossi',
      birth_date: '1990-04-02',
      nationality: null,
      main_role: null,
    })
  })

  it('a missing birth date is null and a date string is normalised', () => {
    expect(candidateInput({ first_name: 'A', last_name: 'B', birth_date: null, nationality: 'IT', main_role: 'Dev' })).toEqual({
      first_name: 'A',
      last_name: 'B',
      birth_date: null,
      nationality: 'IT',
      main_role: 'Dev',
    })
    expect(candidateInput({ first_name: 'A', last_name: 'B', birth_date: '1990-04-02', nationality: null, main_role: null }).birth_date)
      .toBe('1990-04-02')
  })
})
