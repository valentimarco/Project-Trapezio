import type { InUseDetail } from '~/types'
import { ApiError } from '~/utils/apiError'
import type { ConfirmOptions } from '~/composables/useConfirm'

/**
 * The `409 in_use` message and the delete flow every entity page shares.
 *
 * The API reports what still references a record as `InUseDetail[]`, but the
 * live backend only sends the envelope's message today. Both render through
 * `inUseText`: the details when present, a neutral sentence when not.
 */

/** The resource names the backend uses that are not plain plurals. */
const SINGULAR: Record<string, string> = {
  placements: 'placement',
  subscriptions: 'subscription',
  invoices: 'invoice',
  invoice_charges: 'invoice charge',
  clients: 'client',
}

/** One resource in the text: known words, else `_`→space and a simple singular. */
function resourceLabel(resource: string, count: number): string {
  if (count !== 1) return resource.replaceAll('_', ' ')
  return SINGULAR[resource] ?? resource.replaceAll('_', ' ').replace(/s$/, '')
}

/** `Still used by: 12 placements, 1 invoice`; no details → `Still used by other records`. */
export function inUseText(details: InUseDetail[]): string {
  if (details.length === 0) return 'Still used by other records'
  const parts = details.map(detail => `${detail.count} ${resourceLabel(detail.resource, detail.count)}`)
  return `Still used by: ${parts.join(', ')}`
}

export interface DeleteWithConfirmOptions {
  /** The question, e.g. `Delete “Acme S.p.A.”?`. */
  title: string
  /** What deletion does; defaults to the consequence line every entity shares. */
  description?: string
  /** The delete request; a thrown `ApiError` drives the in-use path. */
  run: () => Promise<void>
}

/** The confirmation function from `useConfirm`, injected so this helper runs outside setup. */
export type ConfirmFn = (options: ConfirmOptions) => Promise<boolean>

/**
 * Ask once, run the delete, and turn a `409 in_use` into a final explanation
 * with nothing left to confirm. Any other failure is the caller's to toast.
 * Returns whether the record was deleted.
 */
export async function deleteWithConfirm(confirm: ConfirmFn, options: DeleteWithConfirmOptions): Promise<boolean> {
  const confirmed = await confirm({
    title: options.title,
    description: options.description ?? 'This cannot be undone.',
    confirmLabel: 'Delete',
    danger: true,
  })
  if (!confirmed) return false

  try {
    await options.run()
    return true
  } catch (error) {
    if (error instanceof ApiError && (error.ui.code === 'in_use' || error.status === 409)) {
      const inUse = error.ui.inUse ?? []
      await confirm({
        title: options.title,
        description: inUse.length > 0 ? inUseText(inUse) : error.ui.message,
        confirmLabel: 'Close',
        danger: true,
        inUse,
      })
      return false
    }
    throw error
  }
}
