import { HttpResponse, http } from 'msw'
import type { HttpHandler } from 'msw'
import { mockEmit, mockUuid7, notificationEvent, changedEvent } from '../bridge'
import { saveDb } from '../db'
import type { MockDeps } from '../db'
import { run2Completed, run2Queued, run2Running, RUN_2 } from '../fixtures/runs'
import { runCreatedScenarios } from '../fixtures/invoices'
import type { BillingRun } from '~/types'
import { corsHeaders, errorJson, intParam, preflight } from './passthrough'

/**
 * The billing run fakes. `GET` serves `db.runs` (kept newest first);
 * `POST` replays the canned RUN-2: queued (202) → running after 800 ms
 * → completed after 2 s, at which point the two pre-written run
 * invoices enter the scenarios and the contract's
 * `billing_run_completed` notification plus `changed` events are
 * emitted. A second `POST` while a run is queued or running answers
 * `409 billing_run_running`. The timers are plain `setTimeout`s, so
 * tests drive them with `vi.useFakeTimers()`; each reads the run at
 * fire time and no-ops if it is gone.
 */

export function createBillingRunsHandlers(deps: MockDeps): HttpHandler[] {
  return [
    http.get('*/billing-runs', ({ request }) => {
      const db = deps.db()
      const url = new URL(request.url)
      const limit = intParam(url, 'limit', 50)
      const offset = intParam(url, 'offset', 0)
      return HttpResponse.json({ items: db.runs.slice(offset, offset + limit), total: db.runs.length }, { headers: corsHeaders(request) })
    }),

    http.get('*/billing-runs/:id', ({ request, params }) => {
      const db = deps.db()
      const run = db.runs.find(r => r.id === String(params.id ?? ''))
      if (!run) return errorJson(request, 404, 'not_found', 'Billing run not found')
      return HttpResponse.json(run, { headers: corsHeaders(request) })
    }),

    http.post('*/billing-runs', ({ request }) => {
      const db = deps.db()
      const live = db.runs.find(r => r.status === 'queued' || r.status === 'running')
      if (live) {
        return errorJson(request, 409, 'billing_run_running', 'A billing run is already queued or running', { billing_run_id: live.id })
      }

      // The canned replay. If an earlier replay left RUN-2 in the list,
      // this one gets a fresh minted id and creation time so the list
      // never holds two runs with the same id.
      const queued: BillingRun = db.runs.some(r => r.id === RUN_2)
        ? { ...run2Queued, id: mockUuid7(), created_at: new Date().toISOString() }
        : { ...run2Queued }
      db.runs.unshift(queued)
      saveDb(db)

      const runId = queued.id
      setTimeout(() => {
        // 800 ms: running.
        const db = deps.db()
        const index = db.runs.findIndex(r => r.id === runId && r.status === 'queued')
        if (index === -1) return
        db.runs[index] = { ...run2Running, id: runId }
        saveDb(db)
      }, 800)
      setTimeout(() => {
        // 2 s: completed — the run's pre-written invoices enter the
        // scenarios, then the notification and the changed events.
        const db = deps.db()
        const index = db.runs.findIndex(r => r.id === runId && r.status === 'running')
        if (index === -1) return
        const completed = { ...run2Completed, id: runId }
        db.runs[index] = completed
        for (const scenario of runCreatedScenarios) {
          if (db.scenarios[scenario.current.id] === undefined) db.scenarios[scenario.current.id] = structuredClone(scenario)
        }
        saveDb(db)
        mockEmit(notificationEvent('billing_run_completed', 'Billing run done: 2 new, 2 blocked, 3 ready', {
          billing_run_id: completed.id,
          trigger: completed.trigger,
          counts: completed.counts,
          error: null,
        }))
        mockEmit(changedEvent('invoices'))
        mockEmit(changedEvent('dashboard'))
        mockEmit(changedEvent('billing_runs'))
      }, 2000)

      return HttpResponse.json(queued, { status: 202, headers: corsHeaders(request) })
    }),

    // ------------------------------------------------------------ preflight
    http.options('*/billing-runs', ({ request }) => preflight(request)),
    http.options('*/billing-runs/:id', ({ request }) => preflight(request)),
  ]
}
