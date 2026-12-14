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
 * `true` when the user confirmed, `false` for Cancel, Close or an
 * `in_use` list that leaves nothing to confirm. Built on `useOverlay`
 * and `ConfirmModal`, after the composable in the Nuxt UI docs.
 */
export function useConfirm(): (o: ConfirmOptions) => Promise<boolean> {
  const overlay = useOverlay()

  return (o: ConfirmOptions) => {
    const modal = overlay.create(ConfirmModal, {
      destroyOnClose: true,
      props: o,
    })
    return modal.open()
  }
}
