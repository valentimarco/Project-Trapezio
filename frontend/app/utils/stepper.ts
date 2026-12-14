import type { ImportJob, ImportStatus, StageEvent } from '~/types'

/**
 * The import flow's step model (design, "Imports → Flow"): one row of eleven
 * steps derived from the import's status, with the stopped/cancelled step
 * recovered from the per-import stage events.
 *
 * Pure and total: an unknown status leaves every step `todo` and no input
 * ever throws, because the status comes off the wire.
 */

export type StepKey = 'upload' | 'profile' | 'plan' | 'split' | 'chunks' | 'resolve' | 'matches' | 'diff' | 'conflicts' | 'commit' | 'done'

export type StepState = 'done' | 'running' | 'waiting' | 'stopped' | 'cancelled' | 'todo'

/** The step's display label; key order is the pipeline order. */
export const stepLabels: Record<StepKey, string> = {
  upload: 'Upload',
  profile: 'Profile',
  plan: 'Plan review',
  split: 'Split',
  chunks: 'Process chunks',
  resolve: 'Resolve',
  matches: 'Matches review',
  diff: 'Diff',
  conflicts: 'Conflicts review',
  commit: 'Commit',
  done: 'Done',
}

const STEP_KEYS = Object.keys(stepLabels) as StepKey[]

/** A `gyver_stage` event's stage → the step it runs (or stopped in). */
const STAGE_STEP: Record<string, StepKey> = {
  profile: 'profile',
  split: 'split',
  chunk: 'chunks',
  resolve: 'resolve',
  diff: 'diff',
  commit: 'commit',
}

export interface FlowStep {
  key: StepKey
  label: string
  state: StepState
  detail?: string
}

interface CurrentStep {
  key: StepKey
  state: StepState
  detail?: string
}

type StepJob = Pick<ImportJob, 'status' | 'error' | 'done_chunks' | 'total_chunks'>

/** The current step the status alone decides; null for failed/cancelled/completed. */
function stepFromStatus(job: StepJob): CurrentStep | null {
  switch (job.status) {
    case 'uploaded':
    case 'profiling':
      return { key: 'profile', state: 'running' }
    case 'awaiting_review':
      return { key: 'plan', state: 'waiting' }
    case 'splitting':
      return { key: 'split', state: 'running' }
    case 'processing':
      return { key: 'chunks', state: 'running', detail: `${job.done_chunks}/${job.total_chunks ?? 0}` }
    case 'resolving':
      return { key: 'resolve', state: 'running' }
    case 'awaiting_matches':
      return { key: 'matches', state: 'waiting' }
    case 'diffing':
      return { key: 'diff', state: 'running' }
    case 'awaiting_commit':
      return { key: 'conflicts', state: 'waiting' }
    case 'commit_queued':
      return { key: 'commit', state: 'running', detail: 'Waiting for another import to finish' }
    case 'committing':
      return { key: 'commit', state: 'running' }
    default:
      return null
  }
}

/**
 * The step a failed/cancelled import stopped in: the newest stage event
 * whose stage is not `pipeline`, defaulting to the profile step.
 */
function stepFromStages(stages: StageEvent[]): StepKey {
  for (let i = stages.length - 1; i >= 0; i--) {
    const event = stages[i]
    if (!event || event.stage === 'pipeline') continue
    return STAGE_STEP[event.stage] ?? 'profile'
  }
  return 'profile'
}

/** All steps, with everything before the current one done and everything after it todo. */
function withCurrent(current: CurrentStep): FlowStep[] {
  const index = STEP_KEYS.indexOf(current.key)
  return STEP_KEYS.map((key, i) => {
    const step: FlowStep = {
      key,
      label: stepLabels[key],
      state: i < index ? 'done' : i > index ? 'todo' : current.state,
    }
    if (i === index && current.detail) step.detail = current.detail
    return step
  })
}

/**
 * The steps for one import: `status` decides the current step, the stage
 * history only for `failed`/`cancelled`, and an `awaiting_commit` import
 * with an error keeps the conflicts review open while the commit step
 * shows where it stopped.
 */
export function deriveSteps(job: StepJob, stages: StageEvent[]): FlowStep[] {
  if (job.status === 'completed') {
    return STEP_KEYS.map(key => ({ key, label: stepLabels[key], state: 'done' }))
  }

  if (job.status === 'awaiting_commit' && job.error) {
    const conflictIndex = STEP_KEYS.indexOf('conflicts')
    const commitIndex = STEP_KEYS.indexOf('commit')
    return STEP_KEYS.map((key, i) => {
      if (i === commitIndex) return { key, label: stepLabels[key], state: 'stopped', detail: job.error! }
      return {
        key,
        label: stepLabels[key],
        state: i < conflictIndex ? 'done' : i === conflictIndex ? 'waiting' : 'todo',
      }
    })
  }

  const current: CurrentStep | null =
    job.status === 'failed'
      ? { key: stepFromStages(stages), state: 'stopped', ...(job.error ? { detail: job.error } : {}) }
      : job.status === 'cancelled'
        ? { key: stepFromStages(stages), state: 'cancelled' }
        : stepFromStatus(job)

  if (!current) return STEP_KEYS.map(key => ({ key, label: stepLabels[key], state: 'todo' }))
  return withCurrent(current)
}

/** The review that opens for a status (Tasks 10-13 fill the components in). */
export function reviewFor(status: ImportStatus): 'plan' | 'matches' | 'conflicts' | 'report' | null {
  switch (status) {
    case 'awaiting_review':
      return 'plan'
    case 'awaiting_matches':
      return 'matches'
    case 'awaiting_commit':
      return 'conflicts'
    case 'completed':
    case 'cancelled':
    case 'failed':
      return 'report'
    default:
      return null
  }
}
