import type { ConflictDecisionInput, ConflictWithOwner } from '~/types'
import { ApiError } from './apiError'
import { bulkDecisions, fetchAllConflicts, sendInChunks, type FieldGroup } from './conflicts'
import type { StatusColor } from './statusColor'

/**
 * The conflicts review's bulk run, extracted from the component so its
 * confirm → chunked send → partial-failure reporting stays unit-testable.
 */

export interface BulkToast {
  add(o: { title: string; color: StatusColor }): void
}

export interface BulkConfirmText {
  title: string
  description: string
  confirmLabel: string
}

export interface BulkDecisionDeps {
  fetchAll: (offset: number) => Promise<{ items: ConflictWithOwner[]; total: number }>
  send: (inputs: ConflictDecisionInput[]) => Promise<void>
  confirm: (o: BulkConfirmText) => Promise<boolean>
  toast: BulkToast
  onActionError: (error: unknown) => void
  refresh: () => void
  chunkSize?: number
}

export interface BulkDecisionInput {
  group: Pick<FieldGroup, 'field' | 'entity'>
  decision: 'take_file' | 'keep_db'
  client?: { id: string; label: string }
}

export interface BulkDecisionResult {
  applied: number
  total: number
  cancelled?: boolean
  error?: unknown
}

export async function runBulkDecisions(
  input: BulkDecisionInput,
  deps: BulkDecisionDeps,
): Promise<BulkDecisionResult> {
  let cancelled = false
  let total = 0
  let applied = 0
  try {
    const all = await fetchAllConflicts(offset => deps.fetchAll(offset))
    let target = all.filter(conflict => conflict.field === input.group.field)
    if (input.client) target = target.filter(conflict => conflict.owner?.client_id === input.client?.id)
    const inputs = bulkDecisions(target, input.decision)
    total = inputs.length

    if (!inputs.length) {
      deps.toast.add({ title: 'Nothing to apply', color: 'neutral' })
      return { applied: 0, total: 0 }
    }

    const word = input.decision === 'keep_db' ? 'keep database' : 'take file'
    const noun = inputs.length === 1 ? 'conflict' : 'conflicts'
    const ok = await deps.confirm({
      title: input.decision === 'keep_db' ? 'Keep the database values' : 'Take the file values',
      description: `Apply ${word} to ${inputs.length} ${noun} of ${input.group.field}${input.client ? ` for ${input.client.label}` : ''}? This replaces any individual decision you already made on these conflicts.`,
      confirmLabel: 'Apply',
    })
    if (!ok) {
      cancelled = true
      return { applied: 0, total, cancelled: true }
    }

    const outcome = await sendInChunks(inputs, deps.send, deps.chunkSize ?? 500)
    applied = outcome.applied
    if (outcome.error) {
      const message = outcome.error instanceof ApiError
        ? outcome.error.ui.message
        : outcome.error instanceof Error ? outcome.error.message : 'Something went wrong'
      deps.toast.add({
        title: outcome.applied
          ? `Applied ${outcome.applied} of ${inputs.length} decisions, then: ${message}`
          : `No decision was applied: ${message}`,
        color: 'error',
      })
      if (outcome.error instanceof ApiError && outcome.error.ui.status) {
        deps.onActionError(outcome.error)
      }
      return { applied, total, error: outcome.error }
    }
    deps.toast.add({ title: `Applied ${word} to ${inputs.length} ${noun}`, color: 'success' })
    return { applied, total }
  } catch (error) {
    deps.onActionError(error)
    return { applied, total, error }
  } finally {
    // A cancelled confirm changed nothing; the other paths refresh the list.
    if (!cancelled) deps.refresh()
  }
}
