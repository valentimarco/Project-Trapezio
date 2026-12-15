import type { PlanColumn, PlanSheet, SheetPlan, Target } from '../../app/types'
import { defaultParserFor } from '../../app/utils/plan'

/**
 * One sheet of a fixture's `.expected.json` (testdata/fixtures/*.expected.json).
 *
 * It is the ground truth the backend's own e2e tests use: the sheet's role
 * and header row, and the header -> target map of its columns.
 */
export interface ExpectedSheet {
  name: string
  role: 'records' | 'continuation' | 'skip'
  header_row: number
  columns: Record<string, string>
  skip_reason?: string
}

export interface ExpectedFile {
  file: string
  sheets: ExpectedSheet[]
  entities: {
    clients: number
    candidates: number
    account_managers: number
    placements: number
    subscriptions: number
  }
  issues: Record<string, number>
}

/**
 * Builds the `SheetPlan` a fixture's expected.json describes from a sheet the
 * backend returned in `GET /imports/{id}/plan`.
 *
 * The column positions/headers come from the sheet's CURRENT plan when it has
 * columns. When the LLM profile fallback left the plan empty (no columns at
 * all), they are derived from `samples.head` at the sheet's header row:
 * index = cell position, header = the cell text (trimmed). Unmapped headers
 * become `ignore`; the expected map's own `extra` targets stay `extra`.
 * Every column gets the catalog default parser for its target.
 */
export function expectedPlanFor(sheet: PlanSheet, expected: ExpectedSheet): SheetPlan {
  const sourceColumns = sheet.plan.columns.length > 0
    ? sheet.plan.columns.map(column => ({ index: column.index, header: column.header }))
    : headerColumns(sheet)

  const targetByHeader = new Map<string, Target>()
  for (const [header, target] of Object.entries(expected.columns)) {
    targetByHeader.set(header.trim(), target as Target)
  }

  const columns: PlanColumn[] = sourceColumns.map(({ index, header }) => {
    const text = String(header ?? '').trim()
    const target = targetByHeader.get(text) ?? 'ignore'
    return {
      index,
      header: text,
      target,
      parser: defaultParserFor(target),
      parser_options: {},
    }
  })

  return {
    name: sheet.name,
    role: expected.role,
    continuation_of: null,
    header_row: expected.header_row,
    skip_reason: expected.role === 'skip' ? expected.skip_reason ?? 'not in the fixture expected plan' : null,
    columns,
    defaults: {},
  }
}

/** The header row cells of the sheet (1-based header row), trimmed. */
function headerColumns(sheet: PlanSheet): { index: number; header: string }[] {
  const headerRow = sheet.header_row ?? sheet.plan.header_row
  if (!headerRow || headerRow < 1) return []
  const row = sheet.samples.head?.[headerRow - 1] ?? []
  return row.map((cell, index) => ({
    index,
    header: String(cell ?? '').trim(),
  }))
}
