import { describe, expect, it, vi } from 'vitest'
import { useRulesSave } from '../../app/composables/useRulesSave'

/**
 * The submit path shared by the Save button and the form's Enter handler:
 * when the Save predicate is false it performs no request at all.
 */

describe('useRulesSave', () => {
  it('does not call save when the draft cannot be saved', async () => {
    const save = vi.fn(async () => {})
    const canSave = false
    const { submit } = useRulesSave({ canSave: () => canSave, save })
    expect(await submit()).toBe(false)
    expect(save).not.toHaveBeenCalled()
  })

  it('calls save once per submit, so two submits call it twice', async () => {
    const save = vi.fn(async () => {})
    const { submit } = useRulesSave({ canSave: () => true, save })
    expect(await submit()).toBe(true)
    expect(await submit()).toBe(true)
    expect(save).toHaveBeenCalledTimes(2)
  })

  it('ignores a second submit while the first save is running', async () => {
    let release!: () => void
    const pending = new Promise<void>((resolve) => { release = resolve })
    const save = vi.fn(() => pending)
    const { submit } = useRulesSave({ canSave: () => true, save })
    const first = submit()
    const second = submit()
    expect(await second).toBe(false)
    expect(save).toHaveBeenCalledTimes(1)
    release()
    expect(await first).toBe(true)
  })
})
