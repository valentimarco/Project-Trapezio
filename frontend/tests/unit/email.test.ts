import { describe, expect, it } from 'vitest'
import { isValidEmail } from '../../app/utils/email'

describe('isValidEmail', () => {
  it('accepts local@domain.tld', () => {
    expect(isValidEmail('fatture@agency.example')).toBe(true)
    expect(isValidEmail('a@b.it')).toBe(true)
  })

  it('rejects malformed or blank addresses', () => {
    expect(isValidEmail('')).toBe(false)
    expect(isValidEmail('not-an-email')).toBe(false)
    expect(isValidEmail('a@b')).toBe(false)
    expect(isValidEmail('a b@c.it')).toBe(false)
    expect(isValidEmail('@c.it')).toBe(false)
  })
})
