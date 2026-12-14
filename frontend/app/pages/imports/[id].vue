<script setup lang="ts">
import { useMutation, useQuery, useQueryCache, type EntryKey } from '@pinia/colada'
import type { ImportJob } from '~/types'
import { useActionError } from '~/composables/useActionError'
import { useImportActions } from '~/composables/useImportActions'
import { useImportStream } from '~/composables/useImportStream'
import { ApiError } from '~/utils/apiError'
import { qk } from '~/utils/queryKeys'
import { IMPORT_POLL_MS, shouldPollImport } from '~/utils/importPoll'
import { deriveSteps, reviewFor } from '~/utils/stepper'

/**
 * The import flow (wireframe *Import · flow*): header actions, the
 * read-only stepper, the action alerts, live counters while a job runs and
 * the review that is waiting below. Server state is the truth: one
 * `GET /imports/{id}` plus the per-import SSE stream, whose `gyver_stage`
 * frames invalidate this query and whose `progress` frames patch the
 * counters through the events plugin.
 */

const route = useRoute()
const importId = computed(() => String(route.params.id))

const { api, unwrap } = useApi()
const queryCache = useQueryCache()
const events = useEventsStore()

const { data: job, error, isPending } = useQuery<ImportJob, ApiError>({
  key: () => qk.imports.one(importId.value),
  query: () => unwrap(api.GET('/imports/{id}', { params: { path: { id: importId.value } } })),
})

useImportStream(importId)

const steps = computed(() => (job.value ? deriveSteps(job.value, events.stageEvents(importId.value)) : []))
const stopped = computed(() => steps.value.find(step => step.state === 'stopped'))
const review = computed(() => (job.value ? reviewFor(job.value.status) : null))
const duplicateOf = computed(() => job.value?.duplicate_of ?? null)
/** The created client ids: the live notification first, the report as the replayed fallback. */
const clientIds = computed(() =>
  events.clientsCreated(importId.value)?.client_ids
  ?? job.value?.report?.created_entities?.clients
  ?? [],
)

const notFound = computed(() => error.value instanceof ApiError && error.value.status === 404)
const canRetryCommit = computed(() => job.value?.status === 'awaiting_commit' && !!job.value.error)

function retryLoad(): void {
  queryCache.invalidateQueries({ key: qk.imports.one(importId.value) as EntryKey })
}

const onActionError = useActionError(importId)

// Safety net behind the live stream: while the pipeline is working, re-read
// the import every few seconds so the page reaches the next step (or Done)
// even when an event is missed. It stops on any human step or end state.
let pollTimer: ReturnType<typeof setInterval> | undefined

function stopPolling(): void {
  if (pollTimer) clearInterval(pollTimer)
  pollTimer = undefined
}

watch(() => job.value?.status, (status) => {
  stopPolling()
  if (shouldPollImport(status)) pollTimer = setInterval(retryLoad, IMPORT_POLL_MS)
}, { immediate: true })

onBeforeUnmount(stopPolling)

const retryCommit = useMutation({
  mutation: () => unwrap(api.POST('/imports/{id}/commit', { params: { path: { id: importId.value } } })),
  onSuccess: () => {
    queryCache.invalidateQueries({ key: qk.imports.one(importId.value) as EntryKey })
    queryCache.invalidateQueries({ key: qk.imports.all as EntryKey })
  },
  onError: onActionError,
})

const { cancel, remove } = useImportActions(importId, () => job.value?.file_name ?? '')
</script>

<template>
  <UDashboardPanel id="import">
    <template #header>
      <FlowHeader v-if="job" :job="job" @cancel="cancel" @remove="remove" />
      <PageHeader v-else title="Import" />
    </template>

    <template #body>
      <div class="space-y-4">
        <template v-if="isPending && !job">
          <USkeleton class="h-20 w-full" />
          <USkeleton class="h-10 w-full" />
          <USkeleton class="h-24 w-full" />
        </template>

        <UEmpty
          v-else-if="notFound"
          icon="i-lucide-file-question"
          title="Import not found"
          description="This import does not exist or was deleted."
        >
          <template #actions>
            <UButton to="/imports" label="Back to imports" />
          </template>
        </UEmpty>

        <UAlert
          v-else-if="error"
          color="error"
          icon="i-lucide-circle-alert"
          title="Cannot load this import"
          :description="error.ui.message"
        >
          <template #actions>
            <UButton
              color="neutral"
              variant="outline"
              size="xs"
              icon="i-lucide-refresh-cw"
              label="Retry"
              @click="retryLoad()"
            />
          </template>
        </UAlert>

        <template v-else-if="job">
          <FlowStepper :steps="steps" />

          <UAlert
            v-if="stopped"
            color="error"
            icon="i-lucide-circle-x"
            :title="`${stopped.label} stopped`"
            :description="stopped.detail ?? 'The import stopped at this step.'"
          >
            <template v-if="canRetryCommit" #actions>
              <UButton
                color="neutral"
                variant="outline"
                size="xs"
                label="Retry commit"
                :loading="retryCommit.isLoading.value"
                @click="retryCommit.mutate()"
              />
            </template>
          </UAlert>

          <UAlert
            v-if="duplicateOf"
            color="warning"
            icon="i-lucide-copy"
            title="Already imported"
            description="This file was already imported; this import was cancelled."
          >
            <template #actions>
              <UButton
                :to="`/imports/${duplicateOf}`"
                color="neutral"
                variant="outline"
                size="xs"
                label="Open the original import"
              />
            </template>
          </UAlert>

          <NewClientsAlert :client-ids="clientIds" />

          <LiveCounters :job="job" />

          <!-- The pipeline above and the human-in-the-loop stage below are two
               separate areas: a rule and room between them. -->
          <div
            v-if="review === 'plan' || review === 'matches' || review === 'conflicts'"
            class="border-default -mx-4 border-t pt-6 sm:-mx-6"
          />

          <PlanReview
            v-if="review === 'plan'"
            :import-id="importId"
          />
          <MatchesReview v-else-if="review === 'matches'" :import-id="importId" />
          <ConflictsReview v-else-if="review === 'conflicts'" :import-id="importId" />
          <ImportReport v-else-if="review === 'report'" :job="job" />
          <ReviewPlaceholder v-else :kind="review" />
        </template>
      </div>
    </template>
  </UDashboardPanel>
</template>
