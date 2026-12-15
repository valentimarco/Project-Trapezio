import { describe, expect, it } from 'vitest'
import { useConfirm } from '../../app/composables/useConfirm'

type OverlayEntry = ReturnType<typeof useOverlay>['overlays'][number]

const OPTIONS = {
  title: 'Delete client "Acme S.p.A."?',
  description: 'The next calculation recreates nothing for it.',
  confirmLabel: 'Delete',
  danger: true,
}

/**
 * `useConfirm` must resolve a strict boolean on every dismissal path. The
 * composable is exercised against the **real** `useOverlay` (no mock), and
 * the test closes the registry entry exactly the way Nuxt UI's
 * `OverlayProvider` does while the modal animates out:
 *
 * - the Confirm / Cancel buttons emit `close(true | false)` → `close(id, value)`;
 * - Esc, a click outside and the header's X only set `open=false`, so the
 *   provider's `after:leave` runs `close(id)` with **no value** — the raw
 *   promise then resolves `undefined`, which the composable must turn
 *   into `false`.
 *
 * A mounted-modal test was avoided on purpose: `after:leave` waits for the
 * close transition, which never ends under happy-dom.
 */
const overlay = useOverlay()

/** Opens a confirmation and hands back its promise and the registry entry driving it. */
function opened() {
  const confirm = useConfirm()
  const result = confirm({ ...OPTIONS })
  const entry: OverlayEntry | undefined = overlay.overlays.at(-1)
  if (!entry) throw new Error('the composable created no overlay')
  return { result, entry }
}

/** `OverlayProvider`: resolve the open promise, then drop the overlay. */
function settled(entry: OverlayEntry, value?: boolean) {
  overlay.close(entry.id, value)
  overlay.unmount(entry.id)
}

describe('useConfirm', () => {
  it('the confirm button resolves true', async () => {
    const { result, entry } = opened()
    settled(entry, true)
    const value = await result
    expect(value).toBe(true)
    expect(typeof value).toBe('boolean')
  })

  it('the cancel button resolves false', async () => {
    const { result, entry } = opened()
    settled(entry, false)
    const value = await result
    expect(value).toBe(false)
    expect(typeof value).toBe('boolean')
  })

  it('a dismissal without a value (Esc, outside click, the X) resolves false', async () => {
    const { result, entry } = opened()
    settled(entry) // after:leave → close(id) with no value
    const value = await result
    expect(value).toBe(false)
    expect(typeof value).toBe('boolean')
  })

  it('wires the options into a destroy-on-close ConfirmModal overlay', () => {
    const { result, entry } = opened()
    expect(entry.destroyOnClose).toBe(true)
    expect(entry.props).toMatchObject(OPTIONS)
    settled(entry) // leave no dangling registry entry behind
    void result
  })
})
