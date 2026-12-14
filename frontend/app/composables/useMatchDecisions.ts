import { reactive } from 'vue'
import type { Match, MatchDecisionInput } from '~/types'
import { createPendingTracker, decisionInput, type MatchChoice } from '~/utils/matches'

/**
 * The per-match decision machine behind Review 2.
 *
 * `pending` is keyed by match id, so two cards can save at the same time and
 * one finishing never clears the other. `decide` resolves to `{ ok }`; the
 * card awaits it to close its Create form only on success, instead of
 * inferring success from a pending flag. A second decision on a match that is
 * already saving is refused without calling the API.
 */

export interface DecisionResult {
  ok: boolean
}

export interface MatchDecisionDeps {
  put(input: MatchDecisionInput): Promise<void>
  onStart?(match: Match): void
  onError(match: Match, error: unknown): void
  onSuccess?(match: Match): void
}

export interface MatchDecisions {
  pending: Record<string, MatchChoice['kind']>
  decide(match: Match, choice: MatchChoice, confirmLeaveCreated?: boolean): Promise<DecisionResult>
  isPending(id: string): boolean
}

export function useMatchDecisions(deps: MatchDecisionDeps): MatchDecisions {
  const pending = reactive<Record<string, MatchChoice['kind']>>({})
  const tracker = createPendingTracker()

  async function decide(
    match: Match,
    choice: MatchChoice,
    confirmLeaveCreated = false,
  ): Promise<DecisionResult> {
    if (!tracker.start(match.id)) return { ok: false }
    pending[match.id] = choice.kind
    deps.onStart?.(match)

    try {
      await deps.put(decisionInput(match, choice, confirmLeaveCreated))
      deps.onSuccess?.(match)
      return { ok: true }
    } catch (error) {
      deps.onError(match, error)
      return { ok: false }
    } finally {
      tracker.finish(match.id)
      delete pending[match.id]
    }
  }

  function isPending(id: string): boolean {
    return tracker.isPending(id)
  }

  return { pending, decide, isPending }
}
