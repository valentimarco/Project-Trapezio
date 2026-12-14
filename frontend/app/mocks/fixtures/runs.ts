import type { BillingRun } from '~/types'

/**
 * The pre-written billing runs. RUN-1 (`completed`, triggered by the
 * import commit that created the six seed invoices) is in the default
 * seed. RUN-2 is the canned manual run `POST /billing-runs` replays:
 * queued → running (800 ms) → completed (2 s) with fixed counts and the
 * two pre-written invoices of `runCreatedScenarios` (fixtures/invoices.ts).
 * Every value is a literal.
 */

export const RUN_1 = '00000000-0000-7000-8000-0000000000f1'
export const RUN_2 = '00000000-0000-7000-8000-0000000000f2'
/** The import whose commit triggered RUN-1 (the seed invoices' `import_job_id`). */
export const IMP_1 = '00000000-0000-7000-8000-0000000000f3'

const ZERO_COUNTS = { created: 0, recalculated: 0, unchanged: 0, blocked: 0, ready_for_review: 0 }

/** The seed's one past run: it created the six fixture invoices. */
export const fixtureRun1: BillingRun = {
  id: RUN_1,
  trigger: 'import_commit',
  status: 'completed',
  import_job_id: IMP_1,
  counts: { created: 6, recalculated: 0, unchanged: 0, blocked: 2, ready_for_review: 2 },
  error: null,
  started_at: '2026-12-01T07:00:00Z',
  finished_at: '2026-12-01T07:00:03Z',
  created_at: '2026-12-01T07:00:00Z',
}

/** RUN-2's three pre-written states, swapped in by the timers. */
export const run2Queued: BillingRun = {
  id: RUN_2,
  trigger: 'manual',
  status: 'queued',
  import_job_id: null,
  counts: { ...ZERO_COUNTS },
  error: null,
  started_at: null,
  finished_at: null,
  created_at: '2026-12-14T08:00:00Z',
}

export const run2Running: BillingRun = {
  ...run2Queued,
  status: 'running',
  started_at: '2026-12-14T08:00:00.800Z',
}

export const run2Completed: BillingRun = {
  ...run2Running,
  status: 'completed',
  counts: { created: 2, recalculated: 4, unchanged: 3, blocked: 2, ready_for_review: 3 },
  finished_at: '2026-12-14T08:00:02Z',
}
