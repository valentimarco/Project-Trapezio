<script lang="ts">
/** One commit modal at a time, even across two quick clicks (module scope, not per instance). */
let openingCommit = false
</script>

<script setup lang="ts">
import { useQuery, useQueryCache, type EntryKey } from '@pinia/colada'
import type { AccordionItem, TabsItem } from '@nuxt/ui'
import { CommitModal } from '#components'
import type {
  ConflictDecisionInput,
  ConflictEntity,
  ConflictWithOwner,
  Match,
  MatchEntity,
  PlanSheet,
} from '~/types'
import { useActionError } from '~/composables/useActionError'
import { forgetRowLookup } from '~/composables/useRowLookup'
import { ApiError } from '~/utils/apiError'
import { runBulkDecisions } from '~/utils/bulkDecisions'
import { demoConflictDecisions } from '~/utils/demoAcceptAll' // TODO(demo): remove
import {
  commitBlocked,
  commitConfirmation,
  groupByField,
  PAGE_SIZE,
  type ConflictSummary,
  type FieldGroup,
} from '~/utils/conflicts'
import { createPendingTracker } from '~/utils/matches'
import { clampPage } from '~/utils/pagination'
import { qk } from '~/utils/queryKeys'

/**
 * Review 3, the diff (wireframe *Review 3 · diff*), the screen where the
 * commit is decided.
 *
 * The summary and the conflicts come from `GET /imports/{id}/conflicts`,
 * paged at 200 and filtered by entity (`?entity=`), grouped by field; both
 * kinds (`db_vs_file`, `within_file`) are always listed together. A pick is one `PUT` and then the whole conflicts prefix and the
 * import are invalidated: a pick can add or remove conflicts and change the
 * blocked records.
 *
 * Names:
 * - sheet names from `GET /plan`, every page, reusing the plan pages Review
 *   1 already cached (read-only) when they cover the plan;
 * - match names from `GET /matches` paged per needed entity, only when the
 *   loaded conflicts own an entity or carry `account_manager` options.
 *
 * Bulk loads every conflict of the entity + field (`kind=db_vs_file`),
 * confirms with the exact count and sends the decisions in one PUT per 500.
 * `owner` is the billing contract's addition and still absent from the real
 * backend: without it the rows fall back to record labels with a lazy row
 * lookup, and the per-client bulk never appears.
 */

const props = defineProps<{
  importId: string
}>()

interface ConflictListPage {
  items: ConflictWithOwner[]
  total: number
  summary: ConflictSummary
}

interface MatchPage {
  items: Match[]
  total: number
}

interface PlanPage {
  sheets: PlanSheet[]
  total: number
}

interface RowError {
  message?: string
  list: string[]
  fields: Record<string, string>
}

const ENTITIES: { value: ConflictEntity; label: string }[] = [
  { value: 'client', label: 'Clients' },
  { value: 'candidate', label: 'Candidates' },
  { value: 'placement', label: 'Placements' },
  { value: 'subscription', label: 'Subscriptions' },
  { value: 'account_manager', label: 'Account managers' },
]

const ENTITY_VALUES = ENTITIES.map(item => item.value)
const MATCH_ENTITIES: MatchEntity[] = ['client', 'candidate', 'account_manager']

/** An import asked to go back to the matches after part of the commit: never offered again in this session. */
const reopenRefused = new Set<string>()

const { api, billing, unwrap } = useApi()
const queryCache = useQueryCache()
const toast = useToast()
const overlay = useOverlay()
const confirm = useConfirm()
const onActionError = useActionError(() => props.importId)
const route = useRoute()
const router = useRouter()

// -- Entity filter, mirrored in the route query ---------------------------
function firstString(value: unknown): string | undefined {
  if (Array.isArray(value)) return typeof value[0] === 'string' ? value[0] : undefined
  return typeof value === 'string' ? value : undefined
}

function normalizeEntity(value: unknown): ConflictEntity {
  const text = firstString(value)
  return ENTITY_VALUES.includes(text as ConflictEntity) ? text as ConflictEntity : 'client'
}

const activeEntity = ref<ConflictEntity>(normalizeEntity(route.query.entity))
const page = ref(1)

const entity = computed({
  get: () => activeEntity.value,
  set: (value: string | number) => { activeEntity.value = String(value) as ConflictEntity },
})

watch(entity, () => {
  page.value = 1
  router.replace({ query: { ...route.query, entity: entity.value } })
})

watch(() => route.query.entity, (value) => {
  const next = normalizeEntity(value)
  if (next !== activeEntity.value) activeEntity.value = next
})

// -- Conflicts list + summary --------------------------------------------
const { data: listData, error: listError, isPending: listPending, isLoading: listLoading } = useQuery<ConflictListPage, ApiError>({
  key: () => [...qk.imports.conflicts(props.importId), 'list', entity.value, page.value],
  query: async () => {
    const query: { entity: ConflictEntity; limit: number; offset: number } = {
      entity: entity.value,
      limit: PAGE_SIZE,
      offset: (page.value - 1) * PAGE_SIZE,
    }
    const data = await unwrap(billing.GET('/imports/{id}/conflicts', {
      params: { path: { id: props.importId }, query },
    }))
    return data as unknown as ConflictListPage
  },
})

const blockedTotal = computed(() =>
  (summary.value?.blocked ?? []).reduce((sum, reason) => sum + reason.count, 0),
)

const items = computed(() => listData.value?.items ?? [])
const total = computed(() => listData.value?.total ?? 0)

/** The summary is on every page; the newest successful one is the truth. */
const summary = ref<ConflictSummary | null>(null)
watch(listData, (data) => {
  if (data?.summary) summary.value = data.summary
}, { immediate: true })

/**
 * A pick or a bulk run can remove conflicts, leaving the open page past the
 * end. Move to the last page that exists; a page that is already valid does
 * not change, so this settles instead of requesting in a loop.
 */
watch(listData, (data) => {
  if (!data) return
  const next = clampPage(page.value, data.total, PAGE_SIZE)
  if (next !== page.value) page.value = next
})

// -- Counts per entity (badge hidden until loaded) -----------------------
function useEntityCount(target: ConflictEntity) {
  return useQuery<{ total: number }, ApiError>({
    key: () => [...qk.imports.conflicts(props.importId), 'count', target],
    query: () => unwrap(api.GET('/imports/{id}/conflicts', {
      params: {
        path: { id: props.importId },
        query: { entity: target, limit: 1, offset: 0 },
      },
    })),
  })
}

const countQueries = ENTITIES.map(item => useEntityCount(item.value))

const entityCounts = computed<Partial<Record<ConflictEntity, number>>>(() => {
  const counts: Partial<Record<ConflictEntity, number>> = {}
  ENTITIES.forEach((item, index) => {
    const value = countQueries[index]?.data.value?.total
    if (value !== undefined) counts[item.value] = value
  })
  return counts
})

const entityTabs = computed<TabsItem[]>(() => ENTITIES.map((item) => {
  const count = entityCounts.value[item.value]
  return {
    label: item.label,
    value: item.value,
    badge: count === undefined
      ? undefined
      : {
          color: count > 0 ? 'warning' as const : 'neutral' as const,
          variant: 'subtle' as const,
          label: String(count),
        },
  }
}))

// -- Sheet names: every plan page, reusing Review 1's cache when it has them
const { data: sheetNames } = useQuery<Record<number, string>, ApiError>({
  key: () => [...qk.imports.plan(props.importId), 'sheet-names'],
  query: async () => {
    const names: Record<number, string> = {}
    let cachedTotal = 0

    for (const entry of queryCache.getEntries({ key: qk.imports.plan(props.importId) })) {
      const cached = entry.state.value.data as PlanPage | undefined
      if (!cached || !Array.isArray(cached.sheets)) continue
      cachedTotal = Math.max(cachedTotal, cached.total)
      for (const sheet of cached.sheets) names[sheet.sheet_index] = sheet.name
    }

    if (cachedTotal > 0 && Object.keys(names).length >= cachedTotal) return names

    let offset = 0
    for (;;) {
      const page = await unwrap(api.GET('/imports/{id}/plan', {
        params: { path: { id: props.importId }, query: { limit: PAGE_SIZE, offset } },
      }))
      for (const sheet of page.sheets) names[sheet.sheet_index] = sheet.name
      offset += page.sheets.length
      if (offset >= page.total || page.sheets.length === 0) break
    }
    return names
  },
})

function sheetName(index: number): string | undefined {
  return sheetNames.value?.[index]
}

// -- Match names, only for the entities this page needs -------------------
const neededMatchEntities = computed<MatchEntity[]>(() => {
  const needed = new Set<MatchEntity>()
  for (const conflict of items.value) {
    if (conflict.import_match_id && MATCH_ENTITIES.includes(conflict.entity as MatchEntity)) {
      needed.add(conflict.entity as MatchEntity)
    }
    if (conflict.field === 'account_manager') needed.add('account_manager')
  }
  return [...needed].sort()
})

const { data: matchNames } = useQuery<Record<string, string>, ApiError>({
  key: () => [...qk.imports.matches(props.importId), 'names', ...neededMatchEntities.value],
  query: async () => {
    const names: Record<string, string> = {}
    for (const target of neededMatchEntities.value) {
      let offset = 0
      for (;;) {
        const page = await unwrap(api.GET('/imports/{id}/matches', {
          params: { path: { id: props.importId }, query: { entity: target, limit: PAGE_SIZE, offset } },
        })) as MatchPage
        for (const match of page.items) names[match.id] = match.source_display
        offset += page.items.length
        if (offset >= page.total || page.items.length === 0) break
      }
    }
    return names
  },
})

function matchName(id: string): string | undefined {
  return matchNames.value?.[id]
}

// -- Grouping and the accordion ------------------------------------------
const groups = computed(() => groupByField(items.value))

function groupFor(field: string): FieldGroup | undefined {
  return groups.value.find(group => group.field === field)
}

function conflictCountLabel(field: string): string {
  const count = groupFor(field)?.items.length ?? 0
  return `${count} ${count === 1 ? 'conflict' : 'conflicts'}`
}

const accordionItems = computed<AccordionItem[]>(() =>
  groups.value.map(group => ({ label: group.field, value: group.field })),
)

const openGroups = ref<string[]>([])
let openFor = ''

watch([entity, groups], ([activeEntityValue, currentGroups]) => {
  const signature = activeEntityValue
  if (!currentGroups.length) {
    openFor = ''
    openGroups.value = []
    return
  }
  if (openFor !== signature) {
    openFor = signature
    openGroups.value = currentGroups.length <= 3 ? currentGroups.map(group => group.field) : []
  }
}, { immediate: true })

// -- Decisions ------------------------------------------------------------
const tracker = createPendingTracker()
const pendingIds = reactive<Record<string, boolean>>({})
const pendingCount = computed(() => Object.keys(pendingIds).length)
const rowErrors = reactive<Record<string, RowError>>({})
const decisions = reactive<Record<string, 'take_file' | 'keep_db'>>({})
const chosen = reactive<Record<string, string>>({})

/** A fresh server page is the truth again; keep overrides only for the gap. */
watch(listData, () => {
  for (const key of Object.keys(decisions)) delete decisions[key]
  for (const key of Object.keys(chosen)) delete chosen[key]
})

function refresh(): void {
  queryCache.invalidateQueries({ key: qk.imports.conflicts(props.importId) as EntryKey })
  queryCache.invalidateQueries({ key: qk.imports.one(props.importId) as EntryKey })
}

async function sendDecisions(inputs: ConflictDecisionInput[]): Promise<void> {
  await unwrap(api.PUT('/imports/{id}/conflicts', {
    params: { path: { id: props.importId } },
    body: { decisions: inputs },
  }))
}

function recordError(conflict: ConflictWithOwner, error: unknown): void {
  if (error instanceof ApiError && error.status === 422) {
    rowErrors[conflict.id] = { message: error.ui.message, list: error.ui.list, fields: error.ui.fields }
  } else {
    onActionError(error)
  }
}

async function decide(conflict: ConflictWithOwner, decision: 'take_file' | 'keep_db'): Promise<void> {
  if (!tracker.start(conflict.id)) return
  pendingIds[conflict.id] = true
  delete rowErrors[conflict.id]
  try {
    await sendDecisions([{ conflict_id: conflict.id, decision }])
    decisions[conflict.id] = decision
    refresh()
  } catch (error) {
    recordError(conflict, error)
  } finally {
    tracker.finish(conflict.id)
    delete pendingIds[conflict.id]
  }
}

async function pick(conflict: ConflictWithOwner, value: string): Promise<void> {
  if (!tracker.start(conflict.id)) return
  pendingIds[conflict.id] = true
  delete rowErrors[conflict.id]
  try {
    await sendDecisions([{ conflict_id: conflict.id, chosen_value: value }])
    chosen[conflict.id] = value
    refresh()
  } catch (error) {
    recordError(conflict, error)
  } finally {
    tracker.finish(conflict.id)
    delete pendingIds[conflict.id]
  }
}

// -- Bulk, per field and (with owners) per client -------------------------
const ownerClients = computed(() => {
  const owners = new Map<string, string>()
  for (const conflict of items.value) {
    const owner = conflict.owner
    if (owner?.client_id) owners.set(owner.client_id, owner.client_name ?? owner.client_id)
  }
  return [...owners.entries()].map(([id, label]) => ({ id, label }))
})

const bulkField = ref<string | null>(null)

async function runBulk(
  group: FieldGroup,
  input: { decision: 'take_file' | 'keep_db'; client?: { id: string; label: string } },
): Promise<void> {
  if (bulkField.value) return
  bulkField.value = group.field
  try {
    await runBulkDecisions({
      group,
      decision: input.decision,
      ...(input.client ? { client: input.client } : {}),
    }, {
      fetchAll: async (offset) => {
        const data = await unwrap(billing.GET('/imports/{id}/conflicts', {
          params: {
            path: { id: props.importId },
            query: { entity: group.entity, kind: 'db_vs_file', limit: PAGE_SIZE, offset },
          },
        }))
        return { items: data.items as ConflictWithOwner[], total: data.total }
      },
      send: sendDecisions,
      confirm,
      toast,
      onActionError,
      refresh,
    })
  } finally {
    bulkField.value = null
  }
}

// -- TODO(demo): DELETE this block, the button below and demoConflictDecisions
// in utils/demoAcceptAll.ts. Accepts the file side of every db-vs-file
// conflict and picks a random option for every within-file conflict, across
// every entity and page, in PUTs of 500.
const acceptAllPending = ref(false)

async function acceptAllDemo(): Promise<void> {
  if (acceptAllPending.value) return
  acceptAllPending.value = true
  try {
    const all: ConflictWithOwner[] = []
    for (const target of ENTITIES) {
      let offset = 0
      for (let guard = 0; guard < 100; guard++) {
        const data = await unwrap(billing.GET('/imports/{id}/conflicts', {
          params: { path: { id: props.importId }, query: { entity: target.value, limit: PAGE_SIZE, offset } },
        }))
        const batch = data.items as ConflictWithOwner[]
        all.push(...batch)
        offset += batch.length
        if (batch.length === 0 || offset >= data.total) break
      }
    }

    const inputs = demoConflictDecisions(all)
    if (!inputs.length) {
      toast.add({ title: 'Nothing left to accept', color: 'warning' })
      return
    }
    for (let from = 0; from < inputs.length; from += 500) {
      await sendDecisions(inputs.slice(from, from + 500))
    }
    toast.add({ title: `Accepted ${inputs.length} conflicts`, color: 'success' })
    refresh()
  } catch (error) {
    if (error instanceof ApiError && error.status === 422) {
      toast.add({ title: 'Some decisions were rejected', description: error.ui.list.join(' · ') || error.ui.message, color: 'error' })
    } else {
      onActionError(error)
    }
  } finally {
    acceptAllPending.value = false
  }
}

function retryConflicts(): void {
  queryCache.invalidateQueries({ key: qk.imports.conflicts(props.importId) as EntryKey })
}

// -- Footer: back to matches and commit ----------------------------------
const reopening = ref(false)
const reopenBlocked = ref(reopenRefused.has(props.importId))
const committing = ref(false)

/** Commit waits for every decision, every bulk chunk and a settled list/summary. */
const commitReason = computed(() => commitBlocked({
  pending: pendingCount.value,
  bulkActive: bulkField.value !== null,
  fetching: listLoading.value,
  committing: committing.value,
  hasSummary: !!summary.value,
  listError: Boolean(listError.value),
}))

async function backToMatches(): Promise<void> {
  if (reopening.value || reopenBlocked.value) return
  reopening.value = true
  try {
    await unwrap(api.POST('/imports/{id}/reopen-matches', { params: { path: { id: props.importId } } }))
    toast.add({ title: 'Back to matches', color: 'success' })
    forgetRowLookup(props.importId)
    queryCache.invalidateQueries({ key: qk.imports.conflicts(props.importId) as EntryKey })
    queryCache.invalidateQueries({ key: qk.imports.one(props.importId) as EntryKey })
  } catch (error) {
    if (error instanceof ApiError && error.status === 409 && error.ui.code === 'commit_started') {
      reopenRefused.add(props.importId)
      reopenBlocked.value = true
      toast.add({ title: 'Part of the import is already written', color: 'warning' })
    } else {
      onActionError(error)
    }
  } finally {
    reopening.value = false
  }
}

async function openCommit(): Promise<void> {
  if (openingCommit || commitReason.value) return
  openingCommit = true
  try {
    const modal = overlay.create(CommitModal, {
      destroyOnClose: true,
      props: { summary: summary.value! },
    })
    const confirmed = await modal.open()
    // The screen may have started saving or refetching while the modal was
    // open: never commit a summary that no longer matches the conflicts.
    const outcome = commitConfirmation(confirmed, commitReason.value)
    if (outcome.toast) toast.add(outcome.toast)
    if (!outcome.commit) return

    committing.value = true
    try {
      await unwrap(api.POST('/imports/{id}/commit', { params: { path: { id: props.importId } } }))
      toast.add({ title: 'Commit started', color: 'success' })
      queryCache.invalidateQueries({ key: qk.imports.one(props.importId) as EntryKey })
      queryCache.invalidateQueries({ key: qk.dashboard as EntryKey })
    } catch (error) {
      onActionError(error)
    } finally {
      committing.value = false
    }
  } finally {
    openingCommit = false
  }
}
</script>

<template>
  <div class="space-y-4">
    <div class="flex flex-wrap items-center gap-3">
      <div class="min-w-0 flex-1">
        <h1 class="text-xl font-semibold">
          Review: Conflicts
        </h1>
        <p v-if="summary" class="text-muted text-sm">
          {{ summary.to_create }} to create · {{ summary.to_update }} to update ·
          {{ summary.not_imported }} not imported · {{ summary.already_invoiced }} already invoiced ·
          {{ blockedTotal }} blocked
        </p>
      </div>
      <div class="ms-auto flex flex-wrap items-center gap-2">
        <!-- TODO(demo): remove this button with acceptAllDemo -->
        <UButton
          color="warning"
          variant="soft"
          icon="i-lucide-shuffle"
          label="Accept all (demo)"
          :loading="acceptAllPending"
          @click="acceptAllDemo()"
        />
      </div>
    </div>

    <div class="flex flex-wrap items-center gap-3">
      <UTabs v-model="entity" :items="entityTabs" variant="link" :content="false" />
      <span v-if="total > items.length" class="text-muted ms-auto text-sm">
        Showing {{ items.length }} of {{ total }}
      </span>
    </div>

    <template v-if="listPending && !listData">
      <USkeleton class="h-24 w-full" />
      <USkeleton class="h-24 w-full" />
    </template>

    <UAlert
      v-else-if="listError"
      color="error"
      icon="i-lucide-circle-alert"
      title="Cannot load the conflicts"
      :description="listError.ui.message"
    >
      <template #actions>
        <UButton
          color="neutral"
          variant="outline"
          size="xs"
          icon="i-lucide-refresh-cw"
          label="Retry"
          @click="retryConflicts()"
        />
      </template>
    </UAlert>

    <template v-else>
      <UEmpty
        v-if="!items.length && total === 0"
        icon="i-lucide-git-compare"
        title="No conflicts"
        description="No conflicts here. The summary above is what the commit will write."
      />

      <USkeleton v-else-if="!items.length" class="h-24 w-full" />

      <UAccordion
        v-else
        v-model="openGroups"
        type="multiple"
        :items="accordionItems"
      >
        <template #default="{ item }">
          <span class="flex flex-wrap items-center gap-2">
            <span class="font-medium">{{ item.label }}</span>
            <UBadge
              color="neutral"
              variant="subtle"
              :label="conflictCountLabel(item.value ?? '')"
            />
            <span v-if="total > items.length" class="text-muted text-xs">
              showing {{ items.length }} of {{ total }}
            </span>
          </span>
        </template>

        <template #body="{ item }">
          <FieldGroup
            v-if="groupFor(item.value ?? '')"
            :import-id="importId"
            :entity="groupFor(item.value ?? '')!.entity"
            :field="groupFor(item.value ?? '')!.field"
            :items="groupFor(item.value ?? '')!.items"
            :decisions="decisions"
            :chosen="chosen"
            :pending-ids="pendingIds"
            :errors="rowErrors"
            :owners="ownerClients"
            :bulk-pending="bulkField === groupFor(item.value ?? '')!.field"
            :match-name="matchName"
            :sheet-name="sheetName"
            @decide="(conflict, decision) => decide(conflict, decision)"
            @pick="(conflict, value) => pick(conflict, value)"
            @bulk="input => runBulk(groupFor(item.value ?? '')!, input)"
          />
        </template>
      </UAccordion>

      <UPagination
        v-if="total > PAGE_SIZE"
        v-model:page="page"
        :total="total"
        :items-per-page="PAGE_SIZE"
        :sibling-count="1"
        show-edges
      />
    </template>

    <USeparator />

    <div class="flex flex-wrap items-center gap-3">
      <UTooltip v-if="reopenBlocked" text="Part of the import is already written">
        <span tabindex="0">
          <UButton label="Back to matches" color="neutral" variant="outline" disabled />
        </span>
      </UTooltip>
      <UButton
        v-else
        label="Back to matches"
        color="neutral"
        variant="outline"
        :loading="reopening"
        @click="backToMatches()"
      />

      <div class="ms-auto flex flex-col items-end gap-1">
        <UButton
          label="Commit"
          :loading="committing"
          :disabled="commitReason !== null"
          @click="openCommit()"
        />
        <span v-if="commitReason" class="text-muted text-xs">
          {{ commitReason }}
        </span>
      </div>
    </div>
  </div>
</template>
