import { describe, expect, it } from 'vitest'
import { deriveSteps, reviewFor, stepLabels } from '../../app/utils/stepper'
import type { ImportJob, ImportStatus, StageEvent } from '../../app/types'

/**
 * The import flow's pure step model (brief Task 9): status → current step,
 * failed/cancelled → the newest non-pipeline stage event, and the waiting
 * review chosen by the three `awaiting_*` statuses.
 */

function j(
  status: ImportStatus,
  error: string | null = null,
  done_chunks = 0,
  total_chunks: number | null = null,
): Pick<ImportJob, 'status' | 'error' | 'done_chunks' | 'total_chunks'> {
  return { status, error, done_chunks, total_chunks }
}

function ev(stage: StageEvent['stage'], phase: StageEvent['phase']): StageEvent {
  return { import_job_id: 'I', stage, phase }
}

const st = (s: ReturnType<typeof deriveSteps>) => Object.fromEntries(s.map(x => [x.key, x.state]))

describe('deriveSteps', () => {
  it('processing', () => {
    const s = st(deriveSteps({ status: 'processing', error: null, done_chunks: 3, total_chunks: 9 }, []))
    expect(s).toMatchObject({ upload: 'done', profile: 'done', plan: 'done', split: 'done', chunks: 'running', resolve: 'todo', done: 'todo' })
  })

  it('awaiting_matches waits', () => { expect(st(deriveSteps(j('awaiting_matches'), [])).matches).toBe('waiting') })

  it('failed in chunk stage marks chunks stopped with error', () => {
    const s = deriveSteps(j('failed', 'chunk 4: unexpected EOF'), [ev('split', 'completed'), ev('chunk', 'started'), ev('chunk', 'stopped')])
    expect(st(s)).toMatchObject({ split: 'done', chunks: 'stopped', resolve: 'todo' })
    expect(s.find(x => x.key === 'chunks')!.detail).toBe('chunk 4: unexpected EOF')
  })

  it('failed without stage events stops at profile', () => { expect(st(deriveSteps(j('failed', 'x'), [])).profile).toBe('stopped') })

  it('failed commit: conflicts waiting, commit stopped', () => {
    expect(st(deriveSteps(j('awaiting_commit', 'lock timeout'), []))).toMatchObject({ diff: 'done', conflicts: 'waiting', commit: 'stopped', done: 'todo' })
  })

  it('cancelled during diff', () => {
    expect(st(deriveSteps(j('cancelled'), [ev('diff', 'started')]))).toMatchObject({ matches: 'done', diff: 'cancelled', conflicts: 'todo' })
  })

  it('completed', () => { expect(Object.values(st(deriveSteps(j('completed'), []))).every(v => v === 'done')).toBe(true) })

  it('uploaded runs the profile step with Upload done', () => {
    expect(st(deriveSteps(j('uploaded'), []))).toMatchObject({ upload: 'done', profile: 'running', plan: 'todo' })
    expect(st(deriveSteps(j('profiling'), []))).toMatchObject({ upload: 'done', profile: 'running', plan: 'todo' })
  })

  it('awaiting_review waits on the plan step', () => {
    expect(st(deriveSteps(j('awaiting_review'), []))).toMatchObject({ profile: 'done', plan: 'waiting', split: 'todo' })
  })

  it('resolving and diffing run their steps', () => {
    expect(st(deriveSteps(j('resolving'), []))).toMatchObject({ chunks: 'done', resolve: 'running', matches: 'todo' })
    expect(st(deriveSteps(j('diffing'), []))).toMatchObject({ matches: 'done', diff: 'running', conflicts: 'todo' })
  })

  it('commit_queued and committing run the commit step', () => {
    const queued = deriveSteps(j('commit_queued'), [])
    expect(st(queued)).toMatchObject({ conflicts: 'done', commit: 'running', done: 'todo' })
    expect(queued.find(x => x.key === 'commit')!.detail).toBe('Waiting for another import to finish')
    expect(st(deriveSteps(j('committing'), []))).toMatchObject({ conflicts: 'done', commit: 'running', done: 'todo' })
  })

  it('processing reports the chunk counts', () => {
    const steps = deriveSteps(j('processing', null, 3, 9), [])
    expect(steps.find(x => x.key === 'chunks')!.detail).toBe('3/9')
  })

  it('failed uses the newest non-pipeline stage event, ignoring pipeline', () => {
    const stages = [ev('chunk', 'started'), ev('resolve', 'started'), ev('pipeline', 'stopped')]
    const steps = deriveSteps(j('failed', 'resolve blew up'), stages)
    expect(st(steps)).toMatchObject({ chunks: 'done', resolve: 'stopped', matches: 'todo' })
    expect(steps.find(x => x.key === 'resolve')!.detail).toBe('resolve blew up')
    expect(steps.find(x => x.key === 'profile')!.detail).toBeUndefined()
  })

  it('cancelled without stage events marks profile cancelled', () => {
    expect(st(deriveSteps(j('cancelled'), []))).toMatchObject({ upload: 'done', profile: 'cancelled', plan: 'todo' })
  })

  it('an unknown status never throws and leaves every step todo', () => {
    expect(Object.values(st(deriveSteps(j('nonsense' as ImportStatus), []))).every(v => v === 'todo')).toBe(true)
  })
})

describe('reviewFor', () => {
  it('maps every status to the review that opens', () => {
    expect(reviewFor('awaiting_review')).toBe('plan')
    expect(reviewFor('awaiting_matches')).toBe('matches')
    expect(reviewFor('awaiting_commit')).toBe('conflicts')
    expect(reviewFor('completed')).toBe('report')
    expect(reviewFor('cancelled')).toBe('report')
    expect(reviewFor('failed')).toBe('report')
    for (const status of ['uploaded', 'profiling', 'splitting', 'processing', 'resolving', 'diffing', 'commit_queued', 'committing'] as ImportStatus[]) {
      expect(reviewFor(status)).toBeNull()
    }
  })
})

describe('stepLabels', () => {
  it('names the eleven steps in pipeline order', () => {
    expect(Object.values(stepLabels)).toEqual([
      'Upload', 'Profile', 'Plan review', 'Split', 'Process chunks', 'Resolve',
      'Matches review', 'Diff', 'Conflicts review', 'Commit', 'Done',
    ])
  })
})
