import { describe, expect, it } from 'vitest'
import { formatBytes, formatDate, formatDateTime, formatMoney, formatPercent, normalizeDecimalInput, plural } from '../../app/utils/format'
import { statusColor } from '../../app/utils/statusColor'

describe('format', () => {
  it('plural counts nouns', () => {
    expect(plural(0, 'record')).toBe('0 records')
    expect(plural(1, 'record')).toBe('1 record')
    expect(plural(2, 'record')).toBe('2 records')
    expect(plural(2, 'address', 'addresses')).toBe('2 addresses')
  })

  it('money', () => {
    expect(formatMoney('35000.00')).toBe('€ 35.000,00'); expect(formatMoney('5.50')).toBe('€ 5,50')
    expect(formatMoney('1234567.89')).toBe('€ 1.234.567,89'); expect(formatMoney(null)).toBe('—')
  })
  it('money keeps the sign before the currency', () => {
    expect(formatMoney('-5.50')).toBe('-€ 5,50')
  })
  it('percent/date', () => {
    expect(formatPercent('15.50')).toBe('15,50%'); expect(formatDate('2026-03-01')).toBe('01/03/2026'); expect(formatDate(null)).toBe('—')
  })
  it('date time', () => {
    // API timestamps are UTC and are shown in Europe/Rome (UTC+1 winter, UTC+2 summer).
    expect(formatDateTime('2026-03-01T14:30:00Z')).toBe('01/03/2026 15:30')
    expect(formatDateTime('2026-07-01T14:30:00Z')).toBe('01/07/2026 16:30')
    expect(formatDateTime('2026-03-01T14:30:00+01:00')).toBe('01/03/2026 14:30')
    expect(formatDateTime(null)).toBe('—'); expect(formatDateTime('garbage')).toBe('—')
  })
  it('bytes', () => { expect(formatBytes(1153433)).toBe('1.1 MB'); expect(formatBytes(900)).toBe('900 B') })
  it('normalizeDecimalInput', () => {
    expect(normalizeDecimalInput('35000')).toBe('35000.00'); expect(normalizeDecimalInput('35000.5')).toBe('35000.50')
    expect(normalizeDecimalInput('35.000,50')).toBe('35000.50'); expect(normalizeDecimalInput('35000,5')).toBe('35000.50')
    expect(normalizeDecimalInput('€ 35.000')).toBe('35000.00'); expect(normalizeDecimalInput(' 15,5 ')).toBe('15.50')
    expect(normalizeDecimalInput('35k')).toBeNull(); expect(normalizeDecimalInput('1,2,3')).toBeNull()
    expect(normalizeDecimalInput('1.234.5')).toBeNull(); expect(normalizeDecimalInput('35000.555')).toBeNull(); expect(normalizeDecimalInput('')).toBeNull()
  })
  it('normalizeDecimalInput extra rules', () => {
    // A single leading sign is kept; more than one sign, or letters anywhere, is rejected.
    expect(normalizeDecimalInput('-15,5')).toBe('-15.50'); expect(normalizeDecimalInput('+15,5')).toBe('15.50')
    expect(normalizeDecimalInput('-5-5')).toBeNull(); expect(normalizeDecimalInput('15-5')).toBeNull()
    // Comma is only ever a decimal separator when no dot is around.
    expect(normalizeDecimalInput('1,234,567')).toBeNull()
    // A dot with one or two digits after it is a decimal separator, not thousands.
    expect(normalizeDecimalInput('12.34')).toBe('12.34'); expect(normalizeDecimalInput('35.0')).toBe('35.00')
    // Only a dot followed by exactly 3 digits after a 1-3 digit group reads as thousands.
    expect(normalizeDecimalInput('35.000.000')).toBe('35000000.00'); expect(normalizeDecimalInput('12345.678')).toBeNull()
    // English grouping works too when a decimal separator disambiguates it.
    expect(normalizeDecimalInput('35,000.50')).toBe('35000.50')
  })
  it('normalizeDecimalInput rejects leading-zero thousands groups', () => {
    // "0.500" is zero with three decimals (rejected), never "500": a leading-zero
    // group is not Italian thousands, so the dot falls through to a decimal dot.
    expect(normalizeDecimalInput('0.500')).toBeNull(); expect(normalizeDecimalInput('0.125')).toBeNull(); expect(normalizeDecimalInput('00.500')).toBeNull()
    expect(normalizeDecimalInput('1.000')).toBe('1000.00'); expect(normalizeDecimalInput('35.000')).toBe('35000.00')
    expect(normalizeDecimalInput('0,5')).toBe('0.50'); expect(normalizeDecimalInput('0.5')).toBe('0.50'); expect(normalizeDecimalInput('0.50')).toBe('0.50')
  })
  it('statusColor', () => {
    expect(statusColor('import', 'awaiting_matches')).toBe('warning'); expect(statusColor('import', 'failed')).toBe('error')
    expect(statusColor('invoice', 'ready_for_review')).toBe('primary'); expect(statusColor('invoice', 'paid')).toBe('success')
    expect(statusColor('delivery', 'failed')).toBe('error'); expect(statusColor('run', 'running')).toBe('info')
  })
  it('statusColor covers every kind', () => {
    expect(statusColor('import', 'uploaded')).toBe('info'); expect(statusColor('import', 'diffing')).toBe('info')
    expect(statusColor('import', 'committing')).toBe('info'); expect(statusColor('import', 'awaiting_review')).toBe('warning')
    expect(statusColor('import', 'awaiting_commit')).toBe('warning'); expect(statusColor('import', 'completed')).toBe('success')
    expect(statusColor('import', 'cancelled')).toBe('neutral')
    expect(statusColor('invoice', 'blocked')).toBe('warning'); expect(statusColor('invoice', 'issued')).toBe('success')
    expect(statusColor('delivery', 'not_sent')).toBe('neutral'); expect(statusColor('delivery', 'queued')).toBe('info')
    expect(statusColor('delivery', 'sent')).toBe('success')
    expect(statusColor('run', 'queued')).toBe('info'); expect(statusColor('run', 'completed')).toBe('success')
    expect(statusColor('run', 'failed')).toBe('error')
  })
  it('statusColor is neutral for unknown statuses', () => {
    expect(statusColor('import', 'whatever')).toBe('neutral'); expect(statusColor('invoice', 'whatever')).toBe('neutral')
    expect(statusColor('delivery', 'whatever')).toBe('neutral'); expect(statusColor('run', 'whatever')).toBe('neutral')
  })
})
