import { describe, expect, it } from 'vitest'
import type { Match } from '../../app/types'
import { pickDemoChoice } from '../../app/utils/demoAcceptAll'

// TODO(demo): delete with app/utils/demoAcceptAll.ts.

function match(suggestions: Match['suggestions']): Match {
  return { id: 'm1', suggestions } as unknown as Match
}

describe('pickDemoChoice', () => {
  it('links to a suggested existing entity', () => {
    const choice = pickDemoChoice(match([{ id: 'e1', name: 'A' }] as Match['suggestions']), ['x'], () => 0)
    expect(choice).toEqual({ kind: 'link', matchedId: 'e1' })
  })

  it('merges into an in-file suggestion, never into itself', () => {
    const suggestions = [{ in_file_match_id: 'm2', name: 'B' }, { in_file_match_id: 'm1', name: 'self' }] as Match['suggestions']
    expect(pickDemoChoice(match(suggestions), [], () => 0.99)).toEqual({ kind: 'merge', mergedInto: 'm2' })
  })

  it('picks by the random value across suggestions', () => {
    const suggestions = [{ id: 'e1' }, { id: 'e2' }] as Match['suggestions']
    expect(pickDemoChoice(match(suggestions), [], () => 0)).toEqual({ kind: 'link', matchedId: 'e1' })
    expect(pickDemoChoice(match(suggestions), [], () => 0.99)).toEqual({ kind: 'link', matchedId: 'e2' })
  })

  it('falls back to the entity list when there is no suggestion', () => {
    expect(pickDemoChoice(match([]), ['a', 'b'], () => 0.6)).toEqual({ kind: 'link', matchedId: 'b' })
  })

  it('returns null when nothing can be picked', () => {
    expect(pickDemoChoice(match([]), [], () => 0.5)).toBeNull()
  })
})
