<script setup lang="ts">
import { useQuery, useQueryCache, type EntryKey } from '@pinia/colada'
import type { TabsItem } from '@nuxt/ui'
import type { Match, MatchDecision, MatchEntity } from '~/types'
import { useActionError } from '~/composables/useActionError'
import { ApiError } from '~/utils/apiError'
import { decisionInput, type MatchChoice } from '~/utils/matches'
import { qk } from '~/utils/queryKeys'

/**
 * Review 2 (wireframe *Review 2*): Matches and Rows.
 *
 * Matches are filtered by entity and decision (`decision` defaults to
 * `pending`), paged at 50 and counted per entity with three tiny
 * `decision=pending&limit=1` queries. Every action is one `PUT` with one
 * decision; the card owns its form and search, this shell owns the network,
 * the pending card, the inline 422 and the refetch.
 *
 * Rows live in `RowsTable`. The footer starts the diff; its 422 message list
 * (pending matches, missing attributes) is the server's, shown above it.
 */

const props = defineProps<{
  importId: string
}>()

interface MatchPage {
  items: Match[]
  total: number
}

interface CardError {
  message?: string
  list: string[]
  fields: Record<string, string>
}

const PAGE_SIZE = 50

const ENTITIES: { value: MatchEntity; label: string }[] = [
  { value: 'client', label: 'Clients' },
  { value: 'candidate', label: 'Candidates' },
  { value: 'account_manager', label: 'Account managers' },
]

const { api, unwrap } = useApi()
const queryCache = useQueryCache()
const toast = useToast()
const onActionError = useActionError(() => props.importId)

// -- Matches list --------------------------------------------------------
const activeEntity = ref('client')
const activeDecision = ref('pending')
const page = ref(1)

const entity = computed({
  get: () => activeEntity.value,
  set: (value: string | number) => { activeEntity.value = String(value) },
})

const decision = computed({
  get: () => activeDecision.value,
  set: (value: string | number) => { activeDecision.value = String(value) },
})

watch([entity, decision], () => {
  page.value = 1
})

const { data: matchesData, error: matchesError, isPending: matchesPending } = useQuery<MatchPage, ApiError>({
  key: () => [...qk.imports.matches(props.importId), entity.value, decision.value, page.value],
  query: () => {
    const query: { entity: MatchEntity; decision?: MatchDecision; limit: number; offset: number } = {
      entity: entity.value as MatchEntity,
      limit: PAGE_SIZE,
      offset: (page.value - 1) * PAGE_SIZE,
    }
    if (decision.value !== 'all') query.decision = decision.value as MatchDecision
    return unwrap(api.GET('/imports/{id}/matches', {
      params: { path: { id: props.importId }, query },
    }))
  },
})

const matches = computed(() => matchesData.value?.items ?? [])
const matchesTotal = computed(() => matchesData.value?.total ?? 0)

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
  return {
    label: item.label,
    value: item.value,
    badge: {
      color: count > 0 ? 'warning' as const : 'neutral' as const,
      variant: 'subtle' as const,
      label: String(count),
    },
  }
}))

const decisionItems = [
  { label: 'pending', value: 'pending' },
  { label: 'link', value: 'link' },
  { label: 'create', value: 'create' },
  { label: 'merge', value: 'merge' },
  { label: 'all', value: 'all' },
]

// -- Merge picker and suggestion names -----------------------------------
const { data: pickerData } = useQuery<MatchPage, ApiError>({
  key: () => [...qk.imports.matches(props.importId), 'picker', entity.value],
  query: () => unwrap(api.GET('/imports/{id}/matches', {
    params: {
      path: { id: props.importId },
      query: { entity: entity.value as MatchEntity, limit: 50, offset: 0 },
    },
  })),
})

const mergeOptions = computed(() => pickerData.value?.items ?? [])

function matchName(id: string): string | undefined {
  return [...matches.value, ...mergeOptions.value].find(match => match.id === id)?.source_display
}

const emptyDescription = computed(() =>
  decision.value === 'pending'
    ? 'No pending matches for this entity.'
    : 'No match matches this filter.',
)

// -- Decisions -----------------------------------------------------------
const pendingMatchId = ref<string | null>(null)
const pendingKind = ref<MatchChoice['kind'] | null>(null)
const matchErrors = reactive<Record<string, CardError>>({})

async function decide(match: Match, choice: MatchChoice, confirmLeaveCreated: boolean): Promise<void> {
  pendingMatchId.value = match.id
  pendingKind.value = choice.kind
  delete matchErrors[match.id]

  try {
    await unwrap(api.PUT('/imports/{id}/matches', {
      params: { path: { id: props.importId } },
      body: { decisions: [decisionInput(match, choice, confirmLeaveCreated)] },
    }))
    queryCache.invalidateQueries({ key: qk.imports.matches(props.importId) as EntryKey })
    queryCache.invalidateQueries({ key: qk.imports.one(props.importId) as EntryKey })
  } catch (e) {
    if (e instanceof ApiError && e.status === 422) {
      matchErrors[match.id] = { message: e.ui.message, list: e.ui.list, fields: e.ui.fields }
    } else {
      onActionError(e)
    }
  } finally {
    pendingMatchId.value = null
    pendingKind.value = null
  }
}

function retryMatches(): void {
  queryCache.invalidateQueries({ key: qk.imports.matches(props.importId) as EntryKey })
}

// -- Review tabs and the diff --------------------------------------------
const activeReviewTab = ref('matches')
const reviewTab = computed({
  get: () => activeReviewTab.value,
  set: (value: string | number) => { activeReviewTab.value = String(value) },
})

const reviewTabs = computed<TabsItem[]>(() => [
  {
    label: 'Matches',
    value: 'matches',
    badge: pendingTotal.value
      ? { color: 'warning' as const, variant: 'subtle' as const, label: String(pendingTotal.value) }
      : undefined,
  },
  { label: 'Rows', value: 'rows' },
])

const diffPending = ref(false)
const diffErrors = ref<string[]>([])

async function startDiff(): Promise<void> {
  if (diffPending.value) return
  diffPending.value = true
  diffErrors.value = []

  try {
    await unwrap(api.POST('/imports/{id}/diff', { params: { path: { id: props.importId } } }))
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
    <UTabs v-model="reviewTab" :items="reviewTabs" :content="false" />

    <template v-if="reviewTab === 'matches'">
      <div class="flex flex-wrap items-center gap-3">
        <UTabs v-model="entity" :items="entityTabs" variant="link" :content="false" />
        <UToggleGroup v-model="decision" :items="decisionItems" />
      </div>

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
        :description="emptyDescription"
      />

      <template v-else>
        <MatchCard
          v-for="match in matches"
          :key="match.id"
          :import-id="importId"
          :match="match"
          :merge-options="mergeOptions"
          :match-name="matchName"
          :pending="pendingMatchId === match.id"
          :pending-action="pendingMatchId === match.id ? pendingKind ?? undefined : undefined"
          :error="matchErrors[match.id]"
          @decide="(choice, confirmLeave) => decide(match, choice, confirmLeave)"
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

    <RowsTable v-else :import-id="importId" />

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

    <USeparator />

    <div class="flex flex-wrap items-center gap-3">
      <span v-if="pendingTotal > 0" class="text-muted text-sm">
        {{ pendingTotal }} {{ pendingTotal === 1 ? 'match' : 'matches' }} still pending
      </span>
      <UButton
        class="ms-auto"
        label="Start diff"
        :loading="diffPending"
        @click="startDiff()"
      />
    </div>
  </div>
</template>
