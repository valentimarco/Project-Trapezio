import type { Match } from '~/types'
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
