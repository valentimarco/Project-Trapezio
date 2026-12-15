<script setup lang="ts">
import { useQuery, useQueryCache, type EntryKey } from '@pinia/colada'
import type { BillingRun } from '~/types'
import { toUiError } from '~/utils/apiError'
import { qk } from '~/utils/queryKeys'
import {
  isRunActive,
  latestRunKey,
  runSummary,
  RUN_POLL_INTERVAL_MS,
  RUN_POLL_MAX_MS,
  shouldPoll,
} from '~/utils/runs'

/**
 * "Calculate now" (design, "Invoices → Calculation"): `POST /billing-runs`
 * and then wait for the run to finish.
 *
 * The newest run (`GET /billing-runs?limit=1`) drives the button, so the
 * loading state survives navigation and a reload. After a start (or a
 * `409 billing_run_running`) a safety poll asks `GET /billing-runs/{id}`
 * every 1.5 s for at most 2 minutes: the SSE `billing_run_completed` /
 * `billing_run_failed` events normally end it first, and both paths only
 * invalidate the same keys, so they are idempotent. The completed toast
 * belongs to the event; only a failure the poll discovers itself toasts.
 */

/**
 * `inline` is the labelled button (home, empty state); `bubble` is the
 * round floating action button on the invoices list, with the last-run
 * summary in its tooltip.
 */
const props = withDefaults(defineProps<{
  variant?: 'inline' | 'bubble'
}>(), {
  variant: 'inline',
})

const { billing, unwrap } = useApi()
const queryCache = useQueryCache()
const toast = useToast()

const { data: latestRunData } = useQuery({
  key: latestRunKey,
  query: () => unwrap(billing.GET('/billing-runs', { params: { query: { limit: 1 } } })),
})

const latestRun = computed<BillingRun | null>(() => latestRunData.value?.items?.[0] ?? null)
const active = computed(() => isRunActive(latestRun.value))

/** A start request in flight; the run itself keeps the button loading after it. */
const pending = ref(false)

let pollTimer: ReturnType<typeof setInterval> | undefined
let pollRunId: string | null = null
let pollStartedAt = 0
/** Runs whose failure this button already toasted (the event path has its own). */
const failedToasted = new Set<string>()

function stopPoll(): void {
  if (pollTimer) clearInterval(pollTimer)
  pollTimer = undefined
  pollRunId = null
}

/** Every key the end of a run changes; the event path invalidates the same ones. */
function invalidateAfterRun(): void {
  void queryCache.invalidateQueries({ key: qk.runs.all as EntryKey })
  void queryCache.invalidateQueries({ key: qk.invoices.all as EntryKey })
  void queryCache.invalidateQueries({ key: qk.dashboard as EntryKey })
}

/** The run reached a terminal state: refresh and, for a failure only, toast once. */
function settle(run: BillingRun): void {
  invalidateAfterRun()
  if (run.status === 'failed' && !failedToasted.has(run.id)) {
    failedToasted.add(run.id)
    toast.add({
      title: 'Billing run failed',
      ...(run.error ? { description: run.error } : {}),
      color: 'error',
    })
  }
}

/** One poll tick: fetch the run, stop on a terminal state, retry on a hiccup until the deadline. */
async function tick(): Promise<void> {
  const id = pollRunId
  if (!id) return
  if (!shouldPoll(latestRun.value, pollStartedAt, Date.now(), RUN_POLL_MAX_MS)) {
    stopPoll()
    return
  }
  try {
    const run = await unwrap(billing.GET('/billing-runs/{id}', { params: { path: { id } } }))
    if (pollRunId !== id) return
    if (isRunActive(run)) {
      // Keep the newest-run cache (and so the navbar summary) in step even
      // when the stream is quiet; the loading state follows it.
      queryCache.setQueryData(latestRunKey(), {
        items: [run],
        total: latestRunData.value?.total ?? 1,
      })
      return
    }
    stopPoll()
    settle(run)
  } catch {
    // A failed poll is retried by the next tick; the deadline bounds it.
  }
}

function startPoll(id: string): void {
  if (pollRunId === id && pollTimer) return
  stopPoll()
  pollRunId = id
  pollStartedAt = Date.now()
  pollTimer = setInterval(() => { void tick() }, RUN_POLL_INTERVAL_MS)
}

/** `409` details: `{billing_run_id}` names the run already going. */
function runningRunId(body: unknown): string | null {
  const details = (body as { error?: { details?: { billing_run_id?: unknown } } } | null)?.error?.details
  return typeof details?.billing_run_id === 'string' ? details.billing_run_id : null
}

/** Adopt the running run from a `409`: show it as the newest and poll it. */
async function adoptRun(id: string): Promise<void> {
  try {
    const run = await unwrap(billing.GET('/billing-runs/{id}', { params: { path: { id } } }))
    queryCache.setQueryData(latestRunKey(), {
      items: [run],
      total: latestRunData.value?.total ?? 1,
    })
    if (isRunActive(run)) startPoll(run.id)
  } catch {
    // Unreadable: the next event still refreshes the list; nothing to adopt.
  }
}

async function calculate(): Promise<void> {
  if (pending.value || active.value) return
  pending.value = true
  try {
    const result = await billing.POST('/billing-runs')
    if (result.response.status === 202 && result.data) {
      queryCache.setQueryData(latestRunKey(), { items: [result.data], total: 1 })
      startPoll(result.data.id)
      return
    }

    const ui = toUiError(result.response.status, result.error)
    if (ui.code === 'billing_run_running') {
      toast.add({ title: 'A calculation is already running', color: 'info' })
      const id = runningRunId(result.error)
      if (id) void adoptRun(id)
      return
    }
    toast.add({ title: ui.message, color: 'error' })
  } catch {
    toast.add({ title: toUiError(0, undefined).message, color: 'error' })
  } finally {
    pending.value = false
  }
}

// An active newest run (a start, an adopted 409, or a page reload mid-run)
// is what the poll watches; a terminal one stops it. The stream's event
// reaches this same watch through the invalidated newest-run query.
watch(latestRun, (run) => {
  if (run && isRunActive(run)) startPoll(run.id)
  else stopPoll()
}, { immediate: true })

onBeforeUnmount(stopPoll)
</script>

<template>
  <UTooltip v-if="props.variant === 'bubble'" :text="runSummary(latestRun)">
    <UButton
      icon="i-lucide-calculator"
      square
      aria-label="Calculate invoices now"
      class="fixed bottom-6 end-6 z-40 size-12 justify-center rounded-full p-0 shadow-lg"
      :loading="pending || active"
      :disabled="pending || active"
      @click="calculate()"
    />
  </UTooltip>
  <UButton
    v-else
    icon="i-lucide-calculator"
    label="Calculate now"
    :loading="pending || active"
    :disabled="pending || active"
    @click="calculate()"
  />
</template>
