<script setup lang="ts">
import { useQuery, useQueryCache, type EntryKey } from '@pinia/colada'
import type { TabsItem } from '@nuxt/ui'
import type { PlanSheet, SheetPlan } from '~/types'
import { useActionError } from '~/composables/useActionError'
import { useImportActions } from '~/composables/useImportActions'
import { ApiError } from '~/utils/apiError'
import { confirmErrorsBySheet } from '~/utils/plan'
import { qk } from '~/utils/queryKeys'

/**
 * Review 1, the plan (wireframe *Review 1 · plan*).
 *
 * Sheets come from `GET /imports/{id}/plan` (50 per page, paged with
 * `UPagination` only past that). Every sheet keeps a local reactive copy of
 * its plan: edits never touch the cached response, and a 600 ms debounce
 * sends `PUT /imports/{id}/plan` with only the sheets that differ from the
 * last saved plan. After a save the sheet is refetched for its new preview,
 * samples, column stats and the server-cleaned plan; edits made while that
 * PUT was in flight are kept.
 *
 * Confirm flushes a pending save first, then `POST /imports/{id}/confirm`.
 * A `422` message list is split by sheet name: the current tab shows its own
 * `UAlert`, every unmatched or off-page message is shown above the tabs, and
 * a badge marks the affected tab. Any other failure goes through
 * `useActionError`, so `wrong_state` refreshes the import.
 */

const props = defineProps<{
  importId: string
  fileName?: string
}>()

interface PlanPage {
  sheets: PlanSheet[]
  total: number
}

const PAGE_SIZE = 50
const SAVE_DEBOUNCE = 600

const { api, unwrap } = useApi()
const queryCache = useQueryCache()
const toast = useToast()
const onActionError = useActionError(() => props.importId)

const page = ref(1)

const { data: planData, error: planError, isPending } = useQuery<PlanPage, ApiError>({
  key: () => [...qk.imports.plan(props.importId), 'sheets', page.value],
  query: () => unwrap(api.GET('/imports/{id}/plan', {
    params: {
      path: { id: props.importId },
      query: { limit: PAGE_SIZE, offset: (page.value - 1) * PAGE_SIZE },
    },
  })),
})

/** Per-sheet local copy, keyed by sheet id; survives page changes. */
const sheetStates = reactive<Record<string, PlanSheet>>({})
/** The plan the server last confirmed, as JSON, for cheap change detection. */
const savedPlans = reactive<Record<string, string>>({})

const activeSheetId = ref('')

const visibleSheets = computed(() => (planData.value?.sheets ?? []).map(sheet => sheetStates[sheet.id] ?? sheet))
const total = computed(() => planData.value?.total ?? 0)
const activeSheet = computed(() => sheetStates[activeSheetId.value])
const otherSheets = computed(() => visibleSheets.value.filter(sheet => sheet.id !== activeSheetId.value))

const activeTab = computed({
  get: () => activeSheetId.value,
  set: (value: string | number) => { activeSheetId.value = String(value) },
})

const errorsBySheet = ref<Record<string, string[]>>({})
const warnings = ref<string[]>([])
const warningsOpen = ref(false)
const saveState = ref<'idle' | 'saving' | 'saved' | 'error'>('idle')
const confirmPending = ref(false)
let confirmed = false

const currentSheetErrors = computed(() =>
  activeSheet.value ? errorsBySheet.value[activeSheet.value.name] ?? [] : [],
)

const tabSheetNames = computed(() => new Set(visibleSheets.value.map(sheet => sheet.name)))

/**
 * Messages for sheets that have no tab here: unmatched details and errors
 * for a sheet on another page. They still need to be visible before Confirm
 * is offered again.
 */
const otherSheetErrors = computed(() => {
  const messages = [...(errorsBySheet.value[''] ?? [])]
  for (const [name, list] of Object.entries(errorsBySheet.value)) {
    if (name !== '' && !tabSheetNames.value.has(name)) messages.push(...list)
  }
  return messages
})

const allSheetNames = computed(() => {
  const names = new Set<string>()
  for (const sheet of Object.values(sheetStates)) names.add(sheet.name)
  for (const sheet of planData.value?.sheets ?? []) names.add(sheet.name)
  return [...names]
})

const tabItems = computed<TabsItem[]>(() => visibleSheets.value.map((sheet) => {
  const errorCount = errorsBySheet.value[sheet.name]?.length ?? 0
  return {
    label: sheet.name,
    value: sheet.id,
    badge: errorCount
      ? { color: 'error' as const, variant: 'solid' as const, label: String(errorCount) }
      : sheet.plan.role === 'skip'
        ? { color: 'neutral' as const, variant: 'subtle' as const, label: 'skipped' }
        : undefined,
  }
}))

const previewRowNumbers = computed(() => {
  const rows = activeSheet.value?.samples.rows
  if (!rows?.length) return undefined
  return rows.every(row => typeof row.row_number === 'number')
    ? rows.map(row => row.row_number as number)
    : undefined
})

const canConfirm = computed(() =>
  !confirmPending.value && saveState.value !== 'saving' && saveState.value !== 'error' && total.value > 0,
)

watch(planData, (data) => {
  if (!data) return
  for (const sheet of data.sheets) {
    if (!sheetStates[sheet.id] || !isDirty(sheet.id)) {
      sheetStates[sheet.id] = clone(sheet)
      savedPlans[sheet.id] = JSON.stringify(sheet.plan)
    }
  }
  if (!activeSheetId.value || !data.sheets.some(sheet => sheet.id === activeSheetId.value)) {
    activeSheetId.value = data.sheets[0]?.id ?? ''
  }
}, { immediate: true })

function clone<T>(value: T): T {
  return JSON.parse(JSON.stringify(value)) as T
}

function isDirty(id: string): boolean {
  const state = sheetStates[id]
  return !!state && JSON.stringify(state.plan) !== savedPlans[id]
}

function dirtyIds(): string[] {
  return Object.keys(sheetStates).filter(isDirty)
}

function hasSaveError(): boolean {
  return saveState.value === 'error'
}

let timer: ReturnType<typeof setTimeout> | undefined
let chain: Promise<void> = Promise.resolve()

function scheduleSave(): void {
  if (timer) clearTimeout(timer)
  timer = setTimeout(() => {
    timer = undefined
    void flushSave()
  }, SAVE_DEBOUNCE)
}

/** A plan edit: keep it local, mark the plan unsaved and debounce the PUT. */
function updatePlan(id: string, plan: SheetPlan): void {
  const state = sheetStates[id]
  if (!state) return
  state.plan = plan
  errorsBySheet.value = {}
  if (saveState.value !== 'saving') saveState.value = 'idle'
  scheduleSave()
}

function updateDefaults(defaults: Record<string, string>): void {
  const state = activeSheet.value
  if (!state) return
  updatePlan(state.id, { ...state.plan, defaults })
}

/** Saves every dirty sheet now; concurrent calls run one after another. */
function flushSave(): Promise<void> {
  if (timer) {
    clearTimeout(timer)
    timer = undefined
  }
  const run = chain.then(() => saveDirty())
  chain = run.catch(() => {})
  return run
}

async function saveDirty(): Promise<void> {
  const ids = dirtyIds()
  if (!ids.length) {
    if (saveState.value !== 'error') saveState.value = 'idle'
    return
  }

  const snapshots: Record<string, string> = {}
  const sheets = ids.map((id) => {
    const plan = clone(sheetStates[id]!.plan)
    snapshots[id] = JSON.stringify(plan)
    return { sheet_id: id, plan }
  })

  saveState.value = 'saving'

  let response: { warnings: string[] }
  try {
    response = await unwrap(api.PUT('/imports/{id}/plan', {
      params: { path: { id: props.importId } },
      body: { sheets },
    }))
  } catch (e) {
    saveState.value = 'error'
    onActionError(e)
    return
  }

  if (response.warnings.length) {
    warnings.value = response.warnings
    warningsOpen.value = true
  }

  for (const item of sheets) {
    try {
      await refreshSheet(item.sheet_id, snapshots[item.sheet_id]!)
    } catch (e) {
      onActionError(e)
    }
  }

  saveState.value = dirtyIds().length ? 'idle' : 'saved'
}

/** Take the server's preview; replace the plan only when it was not edited mid-save. */
async function refreshSheet(id: string, snapshot: string): Promise<void> {
  const detail = await unwrap(api.GET('/imports/{id}/plan/sheets/{sheetId}', {
    params: { path: { id: props.importId, sheetId: id } },
  }))
  const state = sheetStates[id]
  if (!state) return

  state.preview = detail.preview
  state.samples = detail.samples
  state.column_stats = detail.column_stats
  state.total_rows = detail.total_rows

  if (JSON.stringify(state.plan) === snapshot) {
    state.plan = detail.plan
    state.plan_original = detail.plan_original
    state.plan_source = detail.plan_source
    state.mapping_id = detail.mapping_id
    state.role = detail.role
    state.header_row = detail.header_row
  }
  savedPlans[id] = JSON.stringify(detail.plan)
}

async function confirmPlan(): Promise<void> {
  if (!canConfirm.value) return

  await flushSave()
  if (hasSaveError()) return
  if (dirtyIds().length) await flushSave()
  if (hasSaveError() || dirtyIds().length) return

  confirmPending.value = true
  errorsBySheet.value = {}

  try {
    await unwrap(api.POST('/imports/{id}/confirm', { params: { path: { id: props.importId } } }))
    confirmed = true
    queryCache.invalidateQueries({ key: qk.imports.one(props.importId) as EntryKey })
    queryCache.invalidateQueries({ key: qk.imports.plan(props.importId) as EntryKey })
    toast.add({ title: 'Plan confirmed', color: 'success' })
  } catch (e) {
    if (e instanceof ApiError && e.status === 422) {
      errorsBySheet.value = confirmErrorsBySheet(e.ui.list, allSheetNames.value)
    } else {
      onActionError(e)
    }
  } finally {
    confirmPending.value = false
  }
}

function retryPlan(): void {
  queryCache.invalidateQueries({ key: qk.imports.plan(props.importId) as EntryKey })
}

const { cancel } = useImportActions(() => props.importId, () => props.fileName ?? '')

onBeforeUnmount(() => {
  if (timer) {
    clearTimeout(timer)
    timer = undefined
  }
  if (!confirmed && dirtyIds().length) void flushSave()
})
</script>

<template>
  <div class="space-y-4">
    <template v-if="isPending && !planData">
      <USkeleton class="h-10 w-full" />
      <USkeleton class="h-40 w-full" />
      <USkeleton class="h-52 w-full" />
    </template>

    <UAlert
      v-else-if="planError"
      color="error"
      icon="i-lucide-circle-alert"
      title="Cannot load the plan"
      :description="planError.ui.message"
    >
      <template #actions>
        <UButton
          color="neutral"
          variant="outline"
          size="xs"
          icon="i-lucide-refresh-cw"
          label="Retry"
          @click="retryPlan()"
        />
      </template>
    </UAlert>

    <template v-else>
      <UAlert
        v-if="warningsOpen && warnings.length"
        color="warning"
        icon="i-lucide-triangle-alert"
        title="The plan was saved with warnings"
        close
        @update:open="warningsOpen = false"
      >
        <template #description>
          <ul class="list-disc space-y-1 pl-4">
            <li v-for="warning in warnings" :key="warning">
              {{ warning }}
            </li>
          </ul>
        </template>
      </UAlert>

      <UAlert
        v-if="otherSheetErrors.length"
        color="error"
        icon="i-lucide-circle-alert"
        title="Confirm needs attention"
      >
        <template #description>
          <ul class="list-disc space-y-1 pl-4">
            <li v-for="message in otherSheetErrors" :key="message">
              {{ message }}
            </li>
          </ul>
        </template>
      </UAlert>

      <UEmpty
        v-if="!visibleSheets.length && !isPending"
        icon="i-lucide-file-spreadsheet"
        title="No sheets"
        description="This file contains no sheets to plan."
      />

      <template v-else>
        <div class="flex flex-wrap items-center gap-3">
          <UTabs v-model="activeTab" :items="tabItems" :content="false" class="min-w-0 flex-1" />
          <UPagination
            v-if="total > PAGE_SIZE"
            v-model:page="page"
            :total="total"
            :items-per-page="PAGE_SIZE"
            :sibling-count="1"
            show-edges
          />
        </div>

        <template v-if="activeSheet">
          <SheetHeader
            :sheet="activeSheet"
            :others="otherSheets"
            @update:plan="plan => updatePlan(activeSheetId, plan)"
          />

          <ColumnsTable
            :sheet="activeSheet"
            @update:plan="plan => updatePlan(activeSheetId, plan)"
          />

          <SheetDefaults
            :defaults="activeSheet.plan.defaults"
            @update:defaults="updateDefaults"
          />

          <UAlert
            v-if="currentSheetErrors.length"
            color="error"
            icon="i-lucide-circle-alert"
            :title="`Confirm cannot start yet: ${activeSheet.name}`"
          >
            <template #description>
              <ul class="list-disc space-y-1 pl-4">
                <li v-for="message in currentSheetErrors" :key="message">
                  {{ message }}
                </li>
              </ul>
            </template>
          </UAlert>

          <PreviewTable
            :preview="activeSheet.preview"
            :row-numbers="previewRowNumbers"
          />
        </template>
      </template>

      <USeparator />

      <div class="flex flex-wrap items-center gap-3">
        <UBadge v-if="saveState === 'saving'" color="info" variant="subtle" label="Saving…" />
        <UBadge v-else-if="saveState === 'saved'" color="success" variant="subtle" label="Saved" />
        <template v-else-if="saveState === 'error'">
          <UBadge color="error" variant="subtle" label="Save failed" />
          <UButton
            color="neutral"
            variant="outline"
            size="xs"
            icon="i-lucide-refresh-cw"
            label="Retry save"
            @click="flushSave()"
          />
        </template>

        <div class="ms-auto flex flex-wrap items-center gap-2">
          <UButton
            color="neutral"
            variant="outline"
            label="Cancel import"
            @click="cancel()"
          />
          <UButton
            label="Confirm plan"
            :loading="confirmPending"
            :disabled="!canConfirm"
            @click="confirmPlan()"
          />
        </div>
      </div>
    </template>
  </div>
</template>
