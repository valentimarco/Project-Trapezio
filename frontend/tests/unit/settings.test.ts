import { describe, expect, it } from 'vitest'
import type { Settings } from '../../app/types'
import { logoError, settingsForm, settingsInput } from '../../app/utils/settings'

/**
 * Task 19's Settings pure helpers: the local-authority form ↔ strict
 * SettingsInput mapping, validation (including the final data URL length)
 * and the client-side logo type/size gate.
 */

const INPUT_KEYS = ['agency_address', 'agency_email', 'agency_name', 'agency_vat_number', 'logo_data_url']

function form(over: Partial<ReturnType<typeof settingsForm>> = {}) {
  return {
    agency_name: 'Gyver Recruiting',
    agency_email: 'fatture@agency.example',
    agency_address: '',
    agency_vat_number: '',
    logo_data_url: '',
    ...over,
  }
}

function settings(over: Partial<Settings> = {}): Settings {
  return {
    agency_name: 'Gyver Recruiting',
    agency_email: 'fatture@agency.example',
    agency_address: null,
    agency_vat_number: null,
    logo_data_url: null,
    updated_at: null,
    ...over,
  }
}

describe('settingsForm', () => {
  it('maps null values to empty strings and keeps present values', () => {
    expect(settingsForm(settings())).toEqual({
      agency_name: 'Gyver Recruiting',
      agency_email: 'fatture@agency.example',
      agency_address: '',
      agency_vat_number: '',
      logo_data_url: '',
    })
    expect(settingsForm(settings({
      agency_address: 'Via Roma 1',
      agency_vat_number: 'IT01234567890',
      logo_data_url: 'data:image/png;base64,AAAA',
    }))).toEqual({
      agency_name: 'Gyver Recruiting',
      agency_email: 'fatture@agency.example',
      agency_address: 'Via Roma 1',
      agency_vat_number: 'IT01234567890',
      logo_data_url: 'data:image/png;base64,AAAA',
    })
  })

  it('tolerates missing settings', () => {
    expect(settingsForm(undefined as unknown as Settings)).toEqual({
      agency_name: '',
      agency_email: '',
      agency_address: '',
      agency_vat_number: '',
      logo_data_url: '',
    })
  })
})

describe('settingsInput', () => {
  it('returns exactly the five contract keys', () => {
    const result = settingsInput(form())
    expect(result.errors).toBeUndefined()
    expect(result.value).toBeDefined()
    expect(Object.keys(result.value!).sort()).toEqual(INPUT_KEYS)
    expect(result.value).toEqual({
      agency_name: 'Gyver Recruiting',
      agency_email: 'fatture@agency.example',
      agency_address: null,
      agency_vat_number: null,
      logo_data_url: null,
    })
  })

  it('trims values and maps empty optional strings to null', () => {
    const result = settingsInput(form({
      agency_name: '  Gyver Recruiting  ',
      agency_email: '  fatture@agency.example ',
      agency_address: '  Via Roma 1  ',
      agency_vat_number: '   ',
      logo_data_url: '  ',
    }))
    expect(result.errors).toBeUndefined()
    expect(result.value).toEqual({
      agency_name: 'Gyver Recruiting',
      agency_email: 'fatture@agency.example',
      agency_address: 'Via Roma 1',
      agency_vat_number: null,
      logo_data_url: null,
    })
  })

  it('validates required fields, lengths and email shape', () => {
    expect(settingsInput(form({ agency_name: '   ' })).errors).toEqual({ agency_name: 'Required' })
    expect(settingsInput(form({ agency_name: 'x'.repeat(201) })).errors).toEqual({ agency_name: 'At most 200 characters' })
    expect(settingsInput(form({ agency_name: 'x'.repeat(200) })).errors).toBeUndefined()

    expect(settingsInput(form({ agency_email: '' })).errors).toEqual({ agency_email: 'Required' })
    expect(settingsInput(form({ agency_email: 'not-an-email' })).errors).toEqual({ agency_email: 'Enter a valid email' })
    expect(settingsInput(form({ agency_email: 'a@b' })).errors).toEqual({ agency_email: 'Enter a valid email' })
    expect(settingsInput(form({ agency_email: `${'a'.repeat(250)}@b.co` })).errors).toEqual({ agency_email: 'At most 254 characters' })
    expect(settingsInput(form({ agency_email: 'valid@agency.example' })).errors).toBeUndefined()

    expect(settingsInput(form({ agency_address: 'x'.repeat(1001) })).errors).toEqual({ agency_address: 'At most 1000 characters' })
    expect(settingsInput(form({ agency_address: 'x'.repeat(1000) })).errors).toBeUndefined()
    expect(settingsInput(form({ agency_vat_number: 'x'.repeat(51) })).errors).toEqual({ agency_vat_number: 'At most 50 characters' })
  })

  it('validates the final logo data URL length at 1,500,000 characters', () => {
    const atLimit = `data:image/png;base64,${'a'.repeat(1_500_000 - 'data:image/png;base64,'.length)}`
    expect(atLimit.length).toBe(1_500_000)
    expect(settingsInput(form({ logo_data_url: atLimit })).errors).toBeUndefined()
    const tooLong = `${atLimit}a`
    expect(settingsInput(form({ logo_data_url: tooLong })).errors).toEqual({ logo_data_url: 'The logo is too large' })
  })

  it('returns no value when invalid', () => {
    const result = settingsInput(form({ agency_name: '', agency_email: 'nope' }))
    expect(result.value).toBeUndefined()
    expect(settingsInput(form({ agency_name: 'Gyver Recruiting', agency_email: 'a@b' })).value).toBeUndefined()
  })
})

describe('logoError', () => {
  it('accepts PNG, JPEG and SVG images', () => {
    expect(logoError({ size: 100, type: 'image/png' })).toBeNull()
    expect(logoError({ size: 100, type: 'image/jpeg' })).toBeNull()
    expect(logoError({ size: 100, type: 'image/svg+xml' })).toBeNull()
  })

  it('rejects other types with the type message', () => {
    expect(logoError({ size: 100, type: 'image/gif' })).toBe('Use a PNG, JPEG or SVG image')
    expect(logoError({ size: 100, type: 'text/plain' })).toBe('Use a PNG, JPEG or SVG image')
    expect(logoError({ size: 100, type: '' })).toBe('Use a PNG, JPEG or SVG image')
  })

  it('allows exactly 1 MB and rejects one byte more', () => {
    expect(logoError({ size: 1_048_576, type: 'image/png' })).toBeNull()
    expect(logoError({ size: 1_048_577, type: 'image/png' })).toBe('The logo must be 1 MB or smaller')
  })
})
