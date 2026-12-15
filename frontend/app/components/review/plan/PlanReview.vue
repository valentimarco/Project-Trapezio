<script setup lang="ts">
import { useQuery, useQueryCache, type EntryKey } from '@pinia/colada'
import type { TabsItem } from '@nuxt/ui'
import type { PlanSheet, SheetPlan } from '~/types'
import { useActionError } from '~/composables/useActionError'
import { usePlanDrafts } from '~/composables/usePlanDrafts'
import { ApiError } from '~/utils/apiError'
import { confirmErrorsBySheet } from '~/utils/plan'
import { qk } from '~/utils/queryKeys'

/**
 * Review 1, the plan (wireframe *Review 1 · plan*).
 *
 * Sheets come from `GET /imports/{id}/plan` (50 per page, paged with
 * `UPagination` only past that). `usePlanDrafts` owns the local sheet copies:
 * the first time a sheet is seeded it becomes the authority, later plan
 * responses only add sheets they have not seen. A focus refetch or a cached
 * page therefore cannot roll a saved edit back. The saved sheet is written
 * back into every cached plan page, so returning to a page shows the edit.
 *
 * The sheet tabs and the save state + Confirm button share the top row.
 * Below them the active sheet is split into a "Header" section (its
 * "Header Config" fields, then the columns table) and an "Example Parsing"
 * section (the preview grid). `plan.defaults` is still part of the plan sent
 * to the server, but the screen no longer edits it.
 *
 * Confirm flushes a pending save first, then `POST /imports/{id}/confirm`.
 * A `422` message list is split by sheet name: the current tab shows its own
 * `UAlert` just below the top row, every unmatched or off-page message is
 * shown above the tabs, and a badge marks the affected tab. Any other
 * failure goes through `useActionError`, so `wrong_state` refreshes the
 * import.
 */

const props = defineProps<{
  importId: string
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

const {
  sheets: sheetStates,
  saveState,
  warnings,
  lastError,
  dirtyIds,
  seed,
  edit,
  flush,
  retry,
  dispose,
} = usePlanDrafts({
  debounceMs: SAVE_DEBOUNCE,
  savePlan: sheets => unwrap(api.PUT('/imports/{id}/plan', {
    params: { path: { id: props.importId } },
    body: { sheets },
  })),
  fetchSheet: sheetId => unwrap(api.GET('/imports/{id}/plan/sheets/{sheetId}', {
    params: { path: { id: props.importId, sheetId } },
  })),
  onCache: writeSheetToCache,
})

watch(lastError, (error) => {
  if (error) onActionError(error)
})

watch(warnings, (list) => {
  if (list.length) warningsOpen.value = true
})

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
const warningsOpen = ref(false)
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
  seed(data.sheets)
  if (!activeSheetId.value || !data.sheets.some(sheet => sheet.id === activeSheetId.value)) {
    activeSheetId.value = data.sheets[0]?.id ?? ''
  }
}, { immediate: true })

/** Keep every cached plan page's copy of a refreshed sheet current. */
function writeSheetToCache(sheet: PlanSheet): void {
  for (const entry of queryCache.getEntries({ key: qk.imports.plan(props.importId) })) {
    const data = entry.state.value.data as PlanPage | undefined
    if (!data?.sheets?.some(item => item.id === sheet.id)) continue
    queryCache.setQueryData<PlanPage>(entry.key, {
      ...data,
      sheets: data.sheets.map(item => item.id === sheet.id ? sheet : item),
    })
  }
}

/** A plan edit: keep it local, mark the plan unsaved and debounce the PUT. */
function updatePlan(id: string, plan: SheetPlan): void {
  errorsBySheet.value = {}
  edit(id, plan)
}

async function confirmPlan(): Promise<void> {
  if (!canConfirm.value) return

  if (!await flush()) return
  if (dirtyIds().length) {
    if (!await flush()) return
  }
  if (dirtyIds().length) return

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

onBeforeUnmount(() => {
  if (!confirmed && dirtyIds().length) void flush()
  dispose()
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
          <div class="ms-auto flex flex-wrap items-center gap-2">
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
                @click="retry()"
              />
            </template>
            <UButton
              label="Confirm plan"
              :loading="confirmPending"
              :disabled="!canConfirm"
              @click="confirmPlan()"
            />
          </div>
        </div>

        <template v-if="activeSheet">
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

          <section class="space-y-3">
            <div>
              <h1 class="text-xl font-semibold">
                Header
              </h1>
              <p class="text-muted text-sm">
                What this sheet is and how each source column maps to a target.
              </p>
            </div>
            <h2 class="text-lg font-semibold">
              Header Config
            </h2>
            <SheetHeader
              :sheet="activeSheet"
              :others="otherSheets"
              @update:plan="plan => updatePlan(activeSheetId, plan)"
            />
            <ColumnsTable
              :sheet="activeSheet"
              @update:plan="plan => updatePlan(activeSheetId, plan)"
            />
          </section>

          <section class="space-y-3">
            <div>
              <h1 class="text-xl font-semibold">
                Example Parsing
              </h1>
              <p class="text-muted text-sm">
                Sample rows parsed with the current plan.
              </p>
            </div>
            <PreviewTable
              :preview="activeSheet.preview"
              :row-numbers="previewRowNumbers"
            />
          </section>
        </template>
      </template>
    </template>
  </div>
</template>
