import { reactive, ref, type Ref } from 'vue'
import type { PlanSheet, SheetPlan } from '~/types'

/**
 * The save side of Review 1, with no Nuxt or API dependency: seeded sheet
 * copies are the authority, edits debounce into one PUT of the dirty sheets,
 * and a saved sheet is merged with the server's preview.
 *
 * `seed` only ever *adds* a sheet. Once held, a sheet is never replaced by a
 * `GET /plan` response again: a focus refetch or a cached page can be older
 * than an edit that already saved, and overwriting it would roll the user's
 * work back and send that old plan on the next save. The only server→local
 * writes for a held sheet are the post-save merge below.
 */

export type PlanSaveState = 'idle' | 'saving' | 'saved' | 'error'

export interface PlanDraftSave {
  sheet_id: string
  plan: SheetPlan
}

export interface PlanDraftDeps {
  savePlan(sheets: PlanDraftSave[]): Promise<{ warnings: string[] }>
  fetchSheet(sheetId: string): Promise<PlanSheet>
  onCache?(sheet: PlanSheet): void
  debounceMs?: number
}

export interface PlanDrafts {
  sheets: Record<string, PlanSheet>
  saveState: Ref<PlanSaveState>
  warnings: Ref<string[]>
  lastError: Ref<unknown>
  isDirty: (sheetId: string) => boolean
  dirtyIds: () => string[]
  seed: (sheets: PlanSheet[]) => void
  edit: (sheetId: string, plan: SheetPlan) => void
  flush: () => Promise<boolean>
  retry: () => Promise<boolean>
  dispose: () => void
}

function clone<T>(value: T): T {
  return JSON.parse(JSON.stringify(value)) as T
}

export function usePlanDrafts(deps: PlanDraftDeps): PlanDrafts {
  const sheets = reactive<Record<string, PlanSheet>>({})
  /** The plan the server last confirmed, as JSON, for cheap change detection. */
  const savedPlans = reactive<Record<string, string>>({})
  const saveState = ref<PlanSaveState>('idle')
  const warnings = ref<string[]>([])
  const lastError = ref<unknown>(null)
  const debounceMs = deps.debounceMs ?? 600

  let timer: ReturnType<typeof setTimeout> | undefined
  let chain: Promise<boolean> = Promise.resolve(true)

  function isDirty(sheetId: string): boolean {
    const state = sheets[sheetId]
    return !!state && JSON.stringify(state.plan) !== savedPlans[sheetId]
  }

  function dirtyIds(): string[] {
    return Object.keys(sheets).filter(isDirty)
  }

  /** Add sheets never seen before; a held sheet is never overwritten. */
  function seed(list: PlanSheet[]): void {
    for (const sheet of list) {
      if (sheets[sheet.id]) continue
      sheets[sheet.id] = clone(sheet)
      savedPlans[sheet.id] = JSON.stringify(sheet.plan)
    }
  }

  function clearTimer(): void {
    if (timer) {
      clearTimeout(timer)
      timer = undefined
    }
  }

  function schedule(): void {
    clearTimer()
    timer = setTimeout(() => {
      timer = undefined
      void flush()
    }, debounceMs)
  }

  function edit(sheetId: string, plan: SheetPlan): void {
    const state = sheets[sheetId]
    if (!state) return
    state.plan = plan
    if (saveState.value !== 'saving') saveState.value = 'idle'
    schedule()
  }

  /** Save every dirty sheet now; concurrent calls run one after another. */
  function flush(): Promise<boolean> {
    clearTimer()
    const run = chain.then(() => saveDirty()).catch((error: unknown) => {
      saveState.value = 'error'
      lastError.value = error
      return false
    })
    chain = run
    return run
  }

  async function saveDirty(): Promise<boolean> {
    const ids = dirtyIds()
    if (!ids.length) return true

    const snapshots: Record<string, string> = {}
    const payload: PlanDraftSave[] = []
    for (const id of ids) {
      const state = sheets[id]
      if (!state) continue
      const plan = clone(state.plan)
      snapshots[id] = JSON.stringify(plan)
      payload.push({ sheet_id: id, plan })
    }

    saveState.value = 'saving'

    let response: { warnings: string[] }
    try {
      response = await deps.savePlan(payload)
    } catch (error) {
      saveState.value = 'error'
      lastError.value = error
      return false
    }

    if (response.warnings.length) warnings.value = response.warnings

    for (const item of payload) {
      let detail: PlanSheet
      try {
        detail = await deps.fetchSheet(item.sheet_id)
      } catch (error) {
        // The PUT succeeded; only the preview refresh failed.
        lastError.value = error
        continue
      }
      mergeSheet(item.sheet_id, snapshots[item.sheet_id]!, detail)
    }

    saveState.value = dirtyIds().length ? 'idle' : 'saved'
    return true
  }

  /**
   * Take the server's preview; replace the plan only when the local copy is
   * still the one that was PUT. A mid-save edit stays local and remains
   * dirty for the next debounce.
   */
  function mergeSheet(sheetId: string, snapshot: string, detail: PlanSheet): void {
    const state = sheets[sheetId]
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
    savedPlans[sheetId] = JSON.stringify(detail.plan)
    deps.onCache?.(clone(state))
  }

  function retry(): Promise<boolean> {
    return flush()
  }

  function dispose(): void {
    clearTimer()
  }

  return {
    sheets,
    saveState,
    warnings,
    lastError,
    isDirty,
    dirtyIds,
    seed,
    edit,
    flush,
    retry,
    dispose,
  }
}
