import { describe, expect, it } from 'vitest'
import type { Match } from '../../app/types'
import type { ConflictWithOwner } from '../../app/types'
import { demoConflictDecisions, pickDemoChoice } from '../../app/utils/demoAcceptAll'

// TODO(demo): delete with app/utils/demoAcceptAll.ts.

function match(suggestions: Match['suggestions']): Match {
  return { id: 'm1', suggestions } as unknown as Match
}

describe('pickDemoChoice', () => {
  it('links to a suggested existing entity', () => {
    const choice = pickDemoChoice(match([{ id: 'e1', name: 'A' }] as Match['suggestions']), ['x'], () => 0)
    expect(choice).toEqual({ kind: 'link', matchedId: 'e1' })
  })

  it('never merges: in-file suggestions are ignored (a bulk PUT with chained merges is rejected whole)', () => {
    const suggestions = [{ in_file_match_id: 'm2', name: 'B' }, { id: 'e9', name: 'C' }] as Match['suggestions']
    for (const roll of [0, 0.5, 0.99]) {
      expect(pickDemoChoice(match(suggestions), [], () => roll)).toEqual({ kind: 'link', matchedId: 'e9' })
    }
  })

  it('picks by the random value across suggestions', () => {
    const suggestions = [{ id: 'e1' }, { id: 'e2' }] as Match['suggestions']
    expect(pickDemoChoice(match(suggestions), [], () => 0)).toEqual({ kind: 'link', matchedId: 'e1' })
    expect(pickDemoChoice(match(suggestions), [], () => 0.99)).toEqual({ kind: 'link', matchedId: 'e2' })
  })

  it('falls back to the entity list when there is no existing suggestion', () => {
    expect(pickDemoChoice(match([]), ['a', 'b'], () => 0.6)).toEqual({ kind: 'link', matchedId: 'b' })
    const onlyInFile = [{ in_file_match_id: 'm2' }] as Match['suggestions']
    expect(pickDemoChoice(match(onlyInFile), ['a'], () => 0)).toEqual({ kind: 'link', matchedId: 'a' })
  })

  it('returns null when nothing can be picked', () => {
    expect(pickDemoChoice(match([]), [], () => 0.5)).toBeNull()
  })
})

describe('demoConflictDecisions', () => {
  const c = (over: Record<string, unknown>) => ({ id: 'c', kind: 'db_vs_file', decision: 'take_file', options: null, chosen_value: null, ...over }) as unknown as ConflictWithOwner

  it('takes the file side of every db-vs-file conflict', () => {
    const out = demoConflictDecisions([c({ id: 'a' }), c({ id: 'b', decision: 'keep_db' })])
    expect(out).toEqual([
      { conflict_id: 'a', decision: 'take_file' },
      { conflict_id: 'b', decision: 'take_file' },
    ])
  })

  it('picks a random option for every within-file conflict, even a preselected one, and skips empty ones', () => {
    const options = [{ value: 'x', rows: '' }, { value: 'y', rows: '' }]
    const within = (id: string, over: Record<string, unknown> = {}) => c({ id, kind: 'within_file', decision: null, options, ...over })
    const out = demoConflictDecisions([within('w1', { chosen_value: 'x' }), within('w2', { options: [] })], () => 0.99)
    expect(out).toEqual([{ conflict_id: 'w1', chosen_value: 'y' }])
  })
})
