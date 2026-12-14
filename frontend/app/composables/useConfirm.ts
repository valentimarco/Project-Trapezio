import { ConfirmModal } from '#components'
import type { InUseDetail } from '~/types'

/** What a confirmation asks: the consequence, the button that triggers it, and, on a `409 in_use`, what still references the record. */
export interface ConfirmOptions {
  title: string
  description: string
  confirmLabel: string
  danger?: boolean
  inUse?: InUseDetail[]
}

/**
 * `const confirm = useConfirm()` → `await confirm({ title, description, confirmLabel, danger?, inUse? })`:
 * `true` only when the user pressed the confirm button. Every other path —
 * Cancel, Close, an `in_use` list that leaves nothing to confirm, and the
 * dismissals that emit no value at all (Esc, a click outside, the header's
 * X, which the overlay resolves as `undefined`) — normalises to `false`,
 * so the promise always settles with a strict boolean. Built on `useOverlay`
 * and `ConfirmModal`, after the composable in the Nuxt UI docs.
 */
export function useConfirm(): (o: ConfirmOptions) => Promise<boolean> {
  const overlay = useOverlay()

  return (o: ConfirmOptions) => {
    const modal = overlay.create(ConfirmModal, {
      destroyOnClose: true,
      props: o,
    })
    // A dismissal closes the overlay without a `close` value (`after:leave`
    // → `close(id)`), which resolves the raw promise with `undefined`.
    return modal.open().then(v => v === true)
  }
}
