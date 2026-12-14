<script setup lang="ts">
import { useQuery, useQueryCache, type EntryKey } from '@pinia/colada'
import type { TabsItem } from '@nuxt/ui'
import type { Match, MatchEntity } from '~/types'
import { useActionError } from '~/composables/useActionError'
import { useMatchDecisions } from '~/composables/useMatchDecisions'
import { ApiError } from '~/utils/apiError'
import { pickDemoChoice } from '~/utils/demoAcceptAll' // TODO(demo): remove
import { useMatchDraftsStore } from '~/stores/matchDrafts'
import {
  candidateAttributeLabels,
  decisionInput,
  missingCandidateAttributes,
  normalizeMatchStage,
  pendingFirst,
  requiredCreateAttributes,
  type MatchChoice,
  type MatchStage,
} from '~/utils/matches'
import { qk } from '~/utils/queryKeys'

/**
 * Review 2 (wireframe *Review 2*): the client-side split of the single
 * server status `awaiting_matches` into two sequential screens, kept in
 * `?stage=missing|matches` (default `missing` unless no row needs review):
 *
 * - "Review: Missing items": `RowsTable`, the rows needing review or with
 *   errors, with the count of rows needing review and the Next button.
 * - "Review: Matches items": every match of the active entity regardless of
 *   decision (pending rows first on the page), paged at 50, with three tiny
 *   `decision=pending&limit=1` count queries for the entity tabs and the
 *   pending footer. Every action is one `PUT` with one decision; the card
 *   owns its form, search and draft, this shell owns the network, the pending
 *   card, the inline 422 and the refetch.
 *
 * The merge picker fetches every match of the entity (`limit` 200 per page)
 * so names and merge targets are not limited to the visible page. Start diff
 * clears the import's match drafts once the server accepts the diff, and
 * leaving the review (unmount) drops any remaining drafts of the import; the
 * diff's 422 message list (pending matches, missing attributes) is the
 * server's, shown above the action row.
 */

const props = defineProps<{
  importId: string
}>()

interface MatchPage {
  items: Match[]
  total: number
}

interface RowCountPage {
  total: number
}

interface CardError {
  message?: string
  list: string[]
  fields: Record<string, string>
}

const PAGE_SIZE = 50
const PICKER_PAGE_SIZE = 200

const ENTITIES: { value: MatchEntity; label: string }[] = [
  { value: 'client', label: 'Clients' },
  { value: 'candidate', label: 'Candidates' },
  { value: 'account_manager', label: 'Account managers' },
]

const { api, unwrap } = useApi()
const queryCache = useQueryCache()
const toast = useToast()
const onActionError = useActionError(() => props.importId)
const matchDrafts = useMatchDraftsStore()
const route = useRoute()
const router = useRouter()

// -- Sub-stage: missing items then matches, mirrored in ?stage= ----------
const rowsNeedingReviewQuery = useQuery<RowCountPage, ApiError>({
  key: () => [...qk.imports.rows(props.importId), 'count', 'needs_review'],
  query: () => unwrap(api.GET('/imports/{id}/rows', {
    params: {
      path: { id: props.importId },
      query: { status: 'needs_review', limit: 1, offset: 0 },
    },
  })),
})

const rowsNeedingReview = computed<number | null>(() =>
  rowsNeedingReviewQuery.data.value?.total ?? null,
)

const stage = computed<MatchStage>(() =>
  normalizeMatchStage(route.query.stage, rowsNeedingReview.value),
)

function setStage(next: MatchStage): void {
  if (stage.value === next && route.query.stage === next) return
  void router.replace({ query: { ...route.query, stage: next } })
}

// -- Matches list --------------------------------------------------------
const activeEntity = ref('client')
const page = ref(1)

const entity = computed({
  get: () => activeEntity.value,
  set: (value: string | number) => { activeEntity.value = String(value) },
})

watch(entity, () => {
  page.value = 1
})

const { data: matchesData, error: matchesError, isPending: matchesPending } = useQuery<MatchPage, ApiError>({
  key: () => [...qk.imports.matches(props.importId), entity.value, page.value],
  query: () => {
    const query: { entity: MatchEntity; limit: number; offset: number } = {
      entity: entity.value as MatchEntity,
      limit: PAGE_SIZE,
      offset: (page.value - 1) * PAGE_SIZE,
    }
    return unwrap(api.GET('/imports/{id}/matches', {
      params: { path: { id: props.importId }, query },
    }))
  },
})

const matches = computed(() => pendingFirst(matchesData.value?.items ?? []))
const matchesTotal = computed(() => matchesData.value?.total ?? 0)

// Loaded candidate create decisions missing first name, last name or role.
// The server still decides whether the diff can start; this only flags them.
const flaggedCandidates = computed(() =>
  matches.value.filter(match => missingCandidateAttributes(match).length > 0),
)
const flaggedCandidateCount = computed(() => flaggedCandidates.value.length)
const flaggedCandidateMissingLabels = computed(() => {
  const missing = new Set<string>()
  for (const match of flaggedCandidates.value) {
    for (const key of missingCandidateAttributes(match)) missing.add(key)
  }
  return candidateAttributeLabels(requiredCreateAttributes('candidate').filter(key => missing.has(key)))
})
const flaggedCandidateAlert = computed(() => {
  const count = flaggedCandidateCount.value
  const labels = flaggedCandidateMissingLabels.value.join(', ')
  return count === 1
    ? `1 candidate to create is missing: ${labels}, fix it before the diff`
    : `${count} candidates to create are missing: ${labels}, fix them before the diff`
})

// -- Counts per entity (pending only) ------------------------------------
function usePendingCount(target: MatchEntity) {
  return useQuery<{ total: number }, ApiError>({
    key: () => [...qk.imports.matches(props.importId), 'count', target],
    query: () => unwrap(api.GET('/imports/{id}/matches', {
      params: {
        path: { id: props.importId },
        query: { entity: target, decision: 'pending', limit: 1, offset: 0 },
      },
    })),
  })
}

const clientCount = usePendingCount('client')
const candidateCount = usePendingCount('candidate')
const managerCount = usePendingCount('account_manager')

const counts = computed<Record<MatchEntity, number>>(() => ({
  client: clientCount.data.value?.total ?? 0,
  candidate: candidateCount.data.value?.total ?? 0,
  account_manager: managerCount.data.value?.total ?? 0,
}))

const pendingTotal = computed(() =>
  counts.value.client + counts.value.candidate + counts.value.account_manager,
)

const entityTabs = computed<TabsItem[]>(() => ENTITIES.map((item) => {
  const count = counts.value[item.value]
  const flagged = item.value === 'candidate' ? flaggedCandidateCount.value : 0
  return {
    label: item.label,
    value: item.value,
    pending: count,
    flagged,
  }
}))

// -- Merge picker names --------------------------------------------------
async function fetchAllEntityMatches(target: MatchEntity): Promise<Match[]> {
  const items: Match[] = []
  let offset = 0
  for (let guard = 0; guard < 50; guard++) {
    const result = await unwrap(api.GET('/imports/{id}/matches', {
      params: {
        path: { id: props.importId },
        query: { entity: target, limit: PICKER_PAGE_SIZE, offset },
      },
    }))
    const batch = result.items ?? []
    items.push(...batch)
    offset += batch.length
    if (batch.length === 0 || offset >= (result.total ?? 0)) break
  }
  return items
}

const { data: pickerData } = useQuery<MatchPage, ApiError>({
  key: () => [...qk.imports.matches(props.importId), 'picker', entity.value],
  query: async () => {
    const items = await fetchAllEntityMatches(entity.value as MatchEntity)
    return { items, total: items.length }
  },
})

const mergeOptions = computed(() => pickerData.value?.items ?? [])

function matchName(id: string): string | undefined {
  return [...matches.value, ...mergeOptions.value].find(match => match.id === id)?.source_display
}

// -- Decisions -----------------------------------------------------------
const matchErrors = reactive<Record<string, CardError>>({})

const { pending: pendingKinds, decide } = useMatchDecisions({
  put: input => unwrap(api.PUT('/imports/{id}/matches', {
    params: { path: { id: props.importId } },
    body: { decisions: [input] },
  })).then(() => undefined),
  onStart: (match) => {
    delete matchErrors[match.id]
  },
  onSuccess: () => {
    queryCache.invalidateQueries({ key: qk.imports.matches(props.importId) as EntryKey })
    queryCache.invalidateQueries({ key: qk.imports.one(props.importId) as EntryKey })
  },
  onError: (match, e) => {
    if (e instanceof ApiError && e.status === 422) {
      matchErrors[match.id] = { message: e.ui.message, list: e.ui.list, fields: e.ui.fields }
    } else {
      onActionError(e)
    }
  },
})

function retryMatches(): void {
  queryCache.invalidateQueries({ key: qk.imports.matches(props.importId) as EntryKey })
}

// Drafts survive leaving the page and coming back (the import is still in
// review). Only once the diff has started are they dropped; the `unmounted`
// hook runs after the cards flushed their pending writes, so nothing is
// written back after the clear.
let diffStarted = false

onUnmounted(() => {
  if (diffStarted) matchDrafts.clearImport(props.importId)
})

// -- TODO(demo): DELETE this block, the button below, utils/demoAcceptAll.ts
// and its test. One random LINK for EVERY pending match of every entity (not
// just the visible page: pages hold decided matches too, so a page can be
// fully decided while hundreds are still pending), sent as a single PUT.
const acceptAllPending = ref(false)

async function demoPendingMatches(target: MatchEntity): Promise<Match[]> {
  const items: Match[] = []
  let offset = 0
  for (let guard = 0; guard < 50; guard++) {
    const result = await unwrap(api.GET('/imports/{id}/matches', {
      params: {
        path: { id: props.importId },
        query: { entity: target, decision: 'pending', limit: PICKER_PAGE_SIZE, offset },
      },
    }))
    const batch = result.items ?? []
    items.push(...batch)
    offset += batch.length
    if (batch.length === 0 || offset >= (result.total ?? 0)) break
  }
  return items
}

async function demoEntityIds(target: MatchEntity): Promise<string[]> {
  if (target === 'client') {
    const page = await unwrap(api.GET('/clients', { params: { query: { limit: 20 } } }))
    return page.items.map(item => item.id)
  }
  if (target === 'candidate') {
    const page = await unwrap(api.GET('/candidates', { params: { query: { limit: 20 } } }))
    return page.items.map(item => item.id)
  }
  const page = await unwrap(api.GET('/account-managers', { params: { query: { limit: 20 } } }))
  return page.items.map(item => item.id)
}

async function acceptAllDemo(): Promise<void> {
  if (acceptAllPending.value) return

  acceptAllPending.value = true
  try {
    const inputs: ReturnType<typeof decisionInput>[] = []
    let pendingCount = 0
    for (const { value: target } of ENTITIES) {
      const pendingMatches = await demoPendingMatches(target)
      pendingCount += pendingMatches.length
      const entityIds = pendingMatches.some(match => !match.suggestions.some(s => s.id))
        ? await demoEntityIds(target)
        : []
      for (const match of pendingMatches) {
        const choice = pickDemoChoice(match, entityIds)
        if (choice) inputs.push(decisionInput(match, choice))
      }
    }
    if (!inputs.length) {
      toast.add({ title: pendingCount ? 'Nothing to pick from for the pending matches' : 'No pending matches', color: 'warning' })
      return
    }

    await unwrap(api.PUT('/imports/{id}/matches', {
      params: { path: { id: props.importId } },
      body: { decisions: inputs },
    }))
    matchDrafts.clearImport(props.importId)
    toast.add({ title: `Accepted ${inputs.length} of ${pendingCount} pending matches`, color: 'success' })
    queryCache.invalidateQueries({ key: qk.imports.matches(props.importId) as EntryKey })
    queryCache.invalidateQueries({ key: qk.imports.one(props.importId) as EntryKey })
  } catch (e) {
    if (e instanceof ApiError && e.status === 422) {
      toast.add({ title: 'Some decisions were rejected', description: e.ui.list.join(' · ') || e.ui.message, color: 'error' })
    } else {
      onActionError(e)
    }
  } finally {
    acceptAllPending.value = false
  }
}

// -- The diff ------------------------------------------------------------
const diffPending = ref(false)
const diffErrors = ref<string[]>([])

async function startDiff(): Promise<void> {
  if (diffPending.value) return
  diffPending.value = true
  diffErrors.value = []

  try {
    await unwrap(api.POST('/imports/{id}/diff', { params: { path: { id: props.importId } } }))
    diffStarted = true
    matchDrafts.clearImport(props.importId)
    toast.add({ title: 'Diff started', color: 'success' })
    queryCache.invalidateQueries({ key: qk.imports.one(props.importId) as EntryKey })
  } catch (e) {
    if (e instanceof ApiError && e.status === 422) diffErrors.value = e.ui.list
    else onActionError(e)
  } finally {
    diffPending.value = false
  }
}
</script>

<template>
  <div class="space-y-4">
    <template v-if="stage === 'missing'">
      <div class="flex flex-wrap items-center gap-3">
        <div class="min-w-0 flex-1">
          <div class="flex flex-wrap items-center gap-2">
            <h1 class="text-xl font-semibold">
              Review: Missing items
            </h1>
            <UBadge
              :color="(rowsNeedingReview ?? 0) > 0 ? 'warning' : 'neutral'"
              variant="subtle"
              :label="String(rowsNeedingReview ?? 0)"
            />
          </div>
          <p class="text-muted text-sm">
            Rows that need review or have errors. Fix or skip them before reviewing matches.
          </p>
        </div>
        <UButton
          label="Next: review matches"
          @click="setStage('matches')"
        />
      </div>

      <RowsTable :import-id="importId" />
    </template>

    <template v-else>
      <UAlert
        v-if="diffErrors.length"
        color="error"
        icon="i-lucide-circle-alert"
        title="The diff cannot start yet"
      >
        <template #description>
          <ul class="list-disc space-y-1 pl-4">
            <li v-for="message in diffErrors" :key="message">
              {{ message }}
            </li>
          </ul>
        </template>
      </UAlert>

      <div class="flex flex-wrap items-center gap-3">
        <div class="min-w-0 flex-1">
          <h1 class="text-xl font-semibold">
            Review: Matches items
          </h1>
          <p class="text-muted text-sm">
            Decide each suggested link, new entity or merge, then start the diff.
          </p>
        </div>
        <div class="ms-auto flex flex-wrap items-center gap-2">
          <span v-if="pendingTotal > 0" class="text-muted text-sm">
            {{ pendingTotal }} {{ pendingTotal === 1 ? 'match' : 'matches' }} still pending
          </span>
          <UButton
            color="neutral"
            variant="outline"
            label="Back to missing items"
            @click="setStage('missing')"
          />
          <!-- TODO(demo): remove this button with acceptAllDemo -->
          <UButton
            color="warning"
            variant="soft"
            icon="i-lucide-shuffle"
            label="Accept all (demo)"
            :loading="acceptAllPending"
            :disabled="pendingTotal === 0"
            @click="acceptAllDemo()"
          />
          <UButton
            label="Start diff"
            :loading="diffPending"
            @click="startDiff()"
          />
        </div>
      </div>

      <UTabs v-model="entity" :items="entityTabs" variant="link" :content="false">
        <template #trailing="{ item }">
          <div class="flex items-center gap-1">
            <UBadge
              :color="item.pending > 0 ? 'warning' : 'neutral'"
              variant="subtle"
              :label="String(item.pending)"
            />
            <UBadge
              v-if="item.flagged > 0"
              size="sm"
              color="warning"
              variant="subtle"
              icon="i-lucide-triangle-alert"
              :label="String(item.flagged)"
            />
          </div>
        </template>
      </UTabs>

      <UAlert
        v-if="flaggedCandidateCount > 0"
        color="warning"
        icon="i-lucide-triangle-alert"
        :title="flaggedCandidateAlert"
      />

      <template v-if="matchesPending && !matchesData">
        <USkeleton class="h-32 w-full" />
        <USkeleton class="h-32 w-full" />
      </template>

      <UAlert
        v-else-if="matchesError"
        color="error"
        icon="i-lucide-circle-alert"
        title="Cannot load the matches"
        :description="matchesError.ui.message"
      >
        <template #actions>
          <UButton
            color="neutral"
            variant="outline"
            size="xs"
            icon="i-lucide-refresh-cw"
            label="Retry"
            @click="retryMatches()"
          />
        </template>
      </UAlert>

      <UEmpty
        v-else-if="!matches.length"
        icon="i-lucide-users"
        title="No matches"
        description="No matches for this entity."
      />

      <template v-else>
        <MatchCard
          v-for="match in matches"
          :key="match.id"
          :import-id="importId"
          :match="match"
          :merge-options="mergeOptions"
          :match-name="matchName"
          :pending="!!pendingKinds[match.id]"
          :pending-action="pendingKinds[match.id]"
          :error="matchErrors[match.id]"
          @decide="(choice, confirmLeave, done) => decide(match, choice, confirmLeave).then(done)"
        />

        <UPagination
          v-if="matchesTotal > PAGE_SIZE"
          v-model:page="page"
          :total="matchesTotal"
          :items-per-page="PAGE_SIZE"
          :sibling-count="1"
          show-edges
        />
      </template>
    </template>
  </div>
</template>
