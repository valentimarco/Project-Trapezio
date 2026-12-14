import type { Match } from '~/types'
import type { MatchChoice } from '~/utils/matches'

/**
 * TODO(demo): DELETE THIS FILE with its test (tests/unit/demoAcceptAll.test.ts),
 * the "Accept all (demo)" button and `acceptAllDemo` in MatchesReview.vue.
 * Demo-only shortcut, not part of the product design.
 *
 * One random decision per match: a random suggestion (an existing entity
 * becomes a link, an in-file match a merge); with no suggestion, a random
 * entity from `entityIds` (a link). `null` when there is nothing to pick.
 */
export function pickDemoChoice(
  match: Match,
  entityIds: string[],
  random: () => number = Math.random,
): MatchChoice | null {
  const options: MatchChoice[] = []

  for (const suggestion of match.suggestions) {
    if (suggestion.id) options.push({ kind: 'link', matchedId: suggestion.id })
    else if (suggestion.in_file_match_id && suggestion.in_file_match_id !== match.id) {
      options.push({ kind: 'merge', mergedInto: suggestion.in_file_match_id })
    }
  }

  if (!options.length) {
    for (const id of entityIds) options.push({ kind: 'link', matchedId: id })
  }

  if (!options.length) return null
  return options[Math.min(options.length - 1, Math.floor(random() * options.length))] ?? null
}
