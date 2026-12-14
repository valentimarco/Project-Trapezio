import { describe, expect, it } from 'vitest'

describe('runtime config', () => {
  it('exposes the public API URL', () => {
    expect(useRuntimeConfig().public.apiUrl).toBe('http://localhost:8080')
  })
})
