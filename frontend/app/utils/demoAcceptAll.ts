import type { ConflictDecisionInput, ConflictWithOwner, Match } from '~/types'
import type { MatchChoice } from '~/utils/matches'

/**
 * TODO(demo): DELETE THIS FILE with its test (tests/unit/demoAcceptAll.test.ts),
 * the "Accept all (demo)" button and `acceptAllDemo` in MatchesReview.vue.
 * Demo-only shortcut, not part of the product design.
 *
 * One random LINK per match: a random suggested existing entity; with no
 * suggestion, a random entity from `entityIds`; `null` when there is nothing
 * to pick. Merges are never picked on purpose: the API applies a bulk PUT in
 * order and rejects the WHOLE batch when a merge targets a match that an
 * earlier decision of the same batch turned into a merge (measured: ~30% of
 * random batches on a real page failed with `merge_target`).
 */
export function pickDemoChoice(
  match: Match,
  entityIds: string[],
  random: () => number = Math.random,
): MatchChoice | null {
  const options: MatchChoice[] = []

  for (const suggestion of match.suggestions) {
    if (suggestion.id) options.push({ kind: 'link', matchedId: suggestion.id })
  }

  if (!options.length) {
    for (const id of entityIds) options.push({ kind: 'link', matchedId: id })
  }

  if (!options.length) return null
  return options[Math.min(options.length - 1, Math.floor(random() * options.length))] ?? null
}

/**
 * TODO(demo): DELETE with the "Accept all (demo)" button of the conflicts
 * review. One decision per conflict: the file side of every db-vs-file
 * conflict, and a random option of every within-file conflict (the server
 * preselects one, so "nothing chosen" is not the case to wait for).
 */
export function demoConflictDecisions(
  conflicts: ConflictWithOwner[],
  random: () => number = Math.random,
): ConflictDecisionInput[] {
  const inputs: ConflictDecisionInput[] = []
  for (const conflict of conflicts) {
    if (conflict.kind === 'db_vs_file') {
      inputs.push({ conflict_id: conflict.id, decision: 'take_file' })
      continue
    }
    const options = conflict.options ?? []
    if (!options.length) continue
    const option = options[Math.min(options.length - 1, Math.floor(random() * options.length))]
    if (option) inputs.push({ conflict_id: conflict.id, chosen_value: option.value })
  }
  return inputs
}
