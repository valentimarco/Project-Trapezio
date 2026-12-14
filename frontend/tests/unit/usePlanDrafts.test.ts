import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { PlanSheet, SheetPlan, Target } from '../../app/types'
import { usePlanDrafts, type PlanDraftDeps } from '../../app/composables/usePlanDrafts'

/**
 * `usePlanDrafts` is Review 1's save machine: seeding is add-only, edits
 * debounce into one PUT of exactly the dirty sheets, a mid-save edit keeps
 * the local plan and stays dirty, and a failed PUT can be retried without
 * losing the sheet. Fake timers pin the 600 ms debounce; fake deps make the
 * PUT and the per-sheet refetch fully controllable.
 */

const DEBOUNCE = 600

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (error: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

function clone<T>(value: T): T {
  return JSON.parse(JSON.stringify(value)) as T
}

function plan(target: Target = 'client.name'): SheetPlan {
  return {
    name: 'Sheet',
    role: 'records',
    header_row: 1,
    columns: [{ index: 0, header: 'Cliente', target, parser: 'text', parser_options: {} }],
  }
}

function sheet(id: string, name: string, target: Target = 'client.name'): PlanSheet {
  const initial = plan(target)
  return {
    id,
    sheet_index: 0,
    name,
    role: 'records',
    header_row: 1,
    mapping_id: null,
    plan: clone(initial),
    plan_original: clone(initial),
    plan_source: 'llm',
    samples: {},
    column_stats: { fill: [1], pruned: [] },
    total_rows: 10,
    preview: [],
  }
}

function withTarget(base: PlanSheet, target: Target): SheetPlan {
  return {
    ...clone(base.plan),
    columns: base.plan.columns.map(column => ({ ...column, target })),
  }
}

function detailOf(base: PlanSheet, planValue: SheetPlan, preview: unknown[][] = []): PlanSheet {
  return {
    ...clone(base),
    plan: clone(planValue),
    preview: preview as PlanSheet['preview'],
  }
}

async function microtasks(times = 12): Promise<void> {
  for (let i = 0; i < times; i++) await Promise.resolve()
}

let savePlan: ReturnType<typeof vi.fn>
let fetchSheet: ReturnType<typeof vi.fn>
let onCache: ReturnType<typeof vi.fn>
let drafts: ReturnType<typeof usePlanDrafts> | undefined

function makeDeps(overrides: Partial<PlanDraftDeps> = {}): PlanDraftDeps {
  return {
    debounceMs: DEBOUNCE,
    savePlan,
    fetchSheet,
    onCache,
    ...overrides,
  }
}

beforeEach(() => {
  vi.useFakeTimers()
  savePlan = vi.fn()
  fetchSheet = vi.fn()
  onCache = vi.fn()
  drafts = undefined
})

afterEach(() => {
  drafts?.dispose()
  drafts = undefined
  vi.useRealTimers()
})

describe('usePlanDrafts', () => {
  it('one edit saves once after 600 ms with only that sheet', async () => {
    const s1 = sheet('S1', 'One')
    savePlan.mockResolvedValue({ warnings: [] })
    fetchSheet.mockResolvedValue(detailOf(s1, withTarget(s1, 'client.name')))
    drafts = usePlanDrafts(makeDeps())
    drafts.seed([s1])

    drafts.edit('S1', withTarget(s1, 'client.fee_percentage'))
    expect(savePlan).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(DEBOUNCE)

    expect(savePlan).toHaveBeenCalledTimes(1)
    const payload = savePlan.mock.calls[0]![0] as { sheet_id: string, plan: SheetPlan }[]
    expect(payload.map(item => item.sheet_id)).toEqual(['S1'])
    expect(payload[0]!.plan.columns[0]!.target).toBe('client.fee_percentage')
    expect(fetchSheet).toHaveBeenCalledWith('S1')
    expect(drafts.isDirty('S1')).toBe(false)
    expect(drafts.saveState.value).toBe('saved')
  })

  it('two rapid edits to different sheets send one PUT with both', async () => {
    const s1 = sheet('S1', 'One')
    const s2 = sheet('S2', 'Two')
    savePlan.mockResolvedValue({ warnings: [] })
    fetchSheet.mockImplementation(async (id: string) => {
      const base = id === 'S1' ? s1 : s2
      return detailOf(base, withTarget(base, 'ignore'))
    })
    drafts = usePlanDrafts(makeDeps())
    drafts.seed([s1, s2])

    drafts.edit('S1', withTarget(s1, 'client.fee_percentage'))
    drafts.edit('S2', withTarget(s2, 'client.fee_percentage'))
    await vi.advanceTimersByTimeAsync(DEBOUNCE)

    expect(savePlan).toHaveBeenCalledTimes(1)
    const payload = savePlan.mock.calls[0]![0] as { sheet_id: string }[]
    expect(payload.map(item => item.sheet_id).sort()).toEqual(['S1', 'S2'])
  })

  it('an edit during an in-flight PUT keeps the local plan, takes the preview, and saves the newer plan', async () => {
    const s1 = sheet('S1', 'One')
    const first = deferred<{ warnings: string[] }>()
    const second = deferred<{ warnings: string[] }>()
    savePlan.mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise)
    const firstDetail = detailOf(s1, withTarget(s1, 'client.name'), [[{ index: 0, header: 'Cliente', target: 'client.name', value: 'server' }]])
    const secondDetail = detailOf(s1, withTarget(s1, 'ignore'), [[{ index: 0, header: 'Cliente', target: 'client.name', value: 'newer' }]])
    fetchSheet.mockResolvedValueOnce(firstDetail).mockResolvedValueOnce(secondDetail)
    drafts = usePlanDrafts(makeDeps())
    drafts.seed([s1])

    drafts.edit('S1', withTarget(s1, 'client.fee_percentage'))
    await vi.advanceTimersByTimeAsync(DEBOUNCE)
    expect(savePlan).toHaveBeenCalledTimes(1)

    drafts.edit('S1', withTarget(s1, 'ignore'))
    const done = drafts.flush()
    first.resolve({ warnings: [] })
    await microtasks()

    expect(savePlan).toHaveBeenCalledTimes(2)
    const secondPayload = savePlan.mock.calls[1]![0] as { plan: SheetPlan }[]
    expect(secondPayload[0]!.plan.columns[0]!.target).toBe('ignore')
    expect(drafts.sheets.S1!.plan.columns[0]!.target).toBe('ignore')
    expect(drafts.sheets.S1!.preview).toEqual(firstDetail.preview)
    expect(onCache).toHaveBeenCalled()

    second.resolve({ warnings: [] })
    expect(await done).toBe(true)
    expect(drafts.isDirty('S1')).toBe(false)
  })

  it('seeding older data never overwrites a held, already-saved sheet', async () => {
    const s1 = sheet('S1', 'One')
    const older = clone(s1)
    const savedPlan = withTarget(s1, 'client.fee_percentage')
    savePlan.mockResolvedValue({ warnings: [] })
    fetchSheet.mockResolvedValue(detailOf(s1, savedPlan))
    drafts = usePlanDrafts(makeDeps())
    drafts.seed([s1])

    drafts.edit('S1', savedPlan)
    await vi.advanceTimersByTimeAsync(DEBOUNCE)
    expect(drafts.isDirty('S1')).toBe(false)

    // A focus refetch or a cached page with the pre-edit plan.
    drafts.seed([older])
    expect(drafts.sheets.S1!.plan.columns[0]!.target).toBe('client.fee_percentage')

    drafts.edit('S1', withTarget(s1, 'ignore'))
    await vi.advanceTimersByTimeAsync(DEBOUNCE)
    const lastPayload = savePlan.mock.calls.at(-1)![0] as { plan: SheetPlan }[]
    expect(lastPayload[0]!.plan.columns[0]!.target).toBe('ignore')
  })

  it('seeding adds a new sheet but leaves the held one alone', () => {
    const s1 = sheet('S1', 'One')
    const s2 = sheet('S2', 'Two')
    savePlan.mockResolvedValue({ warnings: [] })
    fetchSheet.mockResolvedValue(detailOf(s2, s2.plan))
    drafts = usePlanDrafts(makeDeps())
    const edited = withTarget(s1, 'client.fee_percentage')

    drafts.seed([s1])
    drafts.edit('S1', edited)
    drafts.seed([s1, s2])

    expect(drafts.sheets.S1!.plan).toEqual(edited)
    expect(drafts.sheets.S2!.plan).toEqual(s2.plan)
    drafts.dispose()
  })

  it('a failed PUT keeps the sheet dirty and retry re-sends it', async () => {
    const s1 = sheet('S1', 'One')
    savePlan.mockRejectedValueOnce(new Error('offline')).mockResolvedValueOnce({ warnings: [] })
    fetchSheet.mockResolvedValue(detailOf(s1, withTarget(s1, 'ignore')))
    drafts = usePlanDrafts(makeDeps())
    drafts.seed([s1])
    drafts.edit('S1', withTarget(s1, 'ignore'))

    expect(await drafts.flush()).toBe(false)
    expect(drafts.isDirty('S1')).toBe(true)
    expect(drafts.saveState.value).toBe('error')

    expect(await drafts.retry()).toBe(true)
    expect(savePlan).toHaveBeenCalledTimes(2)
    expect(drafts.isDirty('S1')).toBe(false)
    expect(drafts.saveState.value).toBe('saved')
  })

  it('sends no PUT when an edit reverts to the saved plan', async () => {
    const s1 = sheet('S1', 'One')
    savePlan.mockResolvedValue({ warnings: [] })
    fetchSheet.mockResolvedValue(detailOf(s1, s1.plan))
    drafts = usePlanDrafts(makeDeps())
    drafts.seed([s1])

    drafts.edit('S1', clone(s1.plan))
    await vi.advanceTimersByTimeAsync(DEBOUNCE)

    expect(savePlan).not.toHaveBeenCalled()
    expect(drafts.isDirty('S1')).toBe(false)
  })

  it('a stale save response never lands after a newer one', async () => {
    const s1 = sheet('S1', 'One')
    const first = deferred<{ warnings: string[] }>()
    savePlan.mockReturnValueOnce(first.promise).mockResolvedValueOnce({ warnings: [] })
    fetchSheet.mockImplementation(async () => detailOf(s1, withTarget(s1, 'ignore')))
    drafts = usePlanDrafts(makeDeps())
    drafts.seed([s1])

    drafts.edit('S1', withTarget(s1, 'client.fee_percentage'))
    const firstRun = drafts.flush()
    drafts.edit('S1', withTarget(s1, 'ignore'))
    const secondRun = drafts.flush()
    await microtasks()

    // The second save waits for the first: the older response cannot land last.
    expect(savePlan).toHaveBeenCalledTimes(1)
    first.resolve({ warnings: [] })
    await firstRun
    expect(await secondRun).toBe(true)
    expect(drafts.sheets.S1!.plan.columns[0]!.target).toBe('ignore')
    expect(drafts.isDirty('S1')).toBe(false)
  })

  it('flush resolves false when the save failed', async () => {
    const s1 = sheet('S1', 'One')
    savePlan.mockRejectedValue(new Error('offline'))
    drafts = usePlanDrafts(makeDeps())
    drafts.seed([s1])
    drafts.edit('S1', withTarget(s1, 'ignore'))

    expect(await drafts.flush()).toBe(false)
    expect(drafts.saveState.value).toBe('error')
  })

  it('dispose clears the pending debounce', async () => {
    const s1 = sheet('S1', 'One')
    savePlan.mockResolvedValue({ warnings: [] })
    drafts = usePlanDrafts(makeDeps())
    drafts.seed([s1])
    drafts.edit('S1', withTarget(s1, 'ignore'))

    drafts.dispose()
    await vi.advanceTimersByTimeAsync(DEBOUNCE)

    expect(savePlan).not.toHaveBeenCalled()
  })
})
