import type { Parser, PreviewCell, SheetPlan, SheetRole, Target } from '~/types'

/**
 * Review 1's pure model helpers: the enum lists the editor renders, the
 * parser a target starts with, the two immutable column edits and the split
 * of a confirm `422` message list by sheet.
 *
 * Money and percent stay strings here too: this module never parses a value,
 * it only moves plans around.
 */

/**
 * The generated `Target` union, in spec order, with a compile-time check:
 * if the spec gains or loses a member, `satisfies` (extra) or the assertion
 * below (missing) fails, so the editor cannot silently fall behind.
 */
export const TARGETS = [
  'client.name',
  'client.fee_percentage',
  'client.courtesy_emails',
  'client.requires_po',
  'candidate.full_name',
  'candidate.first_name',
  'candidate.last_name',
  'candidate.birth_date',
  'candidate.nationality',
  'candidate.main_role',
  'account_manager.name',
  'account_manager.email',
  'placement.signed_at',
  'placement.start_date',
  'placement.end_date',
  'placement.ral',
  'placement.fee_percentage',
  'placement.fee_amount',
  'placement.fee_invoiced',
  'invoice.number',
  'invoice.issued_at',
  'subscription.amount',
  'subscription.renewal_day',
  'subscription.started_at',
  'subscription.cancelled_at',
  'extra',
  'ignore',
] as const satisfies readonly Target[]

/** The generated `Parser` union, in spec order. */
export const PARSERS = [
  'text',
  'int',
  'money',
  'percent',
  'date',
  'bool',
  'email_list',
  'full_name',
] as const satisfies readonly Parser[]

/** The generated `SheetRole` union. */
export const ROLES = [
  'records',
  'continuation',
  'skip',
] as const satisfies readonly SheetRole[]

/**
 * What each sheet role means, for the role picker's help tooltips. Derived
 * from the backend planner: a records sheet is parsed and imported; a
 * continuation sheet shares its parent sheet's plan; a skipped sheet imports
 * nothing.
 */
export const ROLE_HELP: Record<SheetRole, string> = {
  records: 'A normal data sheet: its rows are parsed and imported as records. Use it for any sheet that carries data to import.',
  continuation: 'A sheet that continues another sheet: it shares its parent\'s plan (columns and defaults). Use it when the same table is split across sheets, and choose the parent sheet under Continuation of.',
  skip: 'The sheet is ignored and no rows are imported from it. Use it for notes, pivots or empty sheets.',
}

// A member present in the generated union but missing from a list would
// never be rendered; these assignments make that a type error.
type MissingTarget = Exclude<Target, (typeof TARGETS)[number]>
type MissingParser = Exclude<Parser, (typeof PARSERS)[number]>
type MissingRole = Exclude<SheetRole, (typeof ROLES)[number]>
const _targetsCoverAll: MissingTarget extends never ? true : MissingTarget = true
const _parsersCoverAll: MissingParser extends never ? true : MissingParser = true
const _rolesCoverAll: MissingRole extends never ? true : MissingRole = true
void _targetsCoverAll
void _parsersCoverAll
void _rolesCoverAll

/** The known `date` formats, in the backend's try order. */
const DATE_FORMATS = [
  'excel_serial',
  'yyyy-mm-dd',
  'dd/mm/yyyy',
  'mm/yyyy',
  'month_name_it yyyy',
  'month_name_en yyyy',
] as const

const DEFAULT_PARSER: Record<Target, Parser> = {
  'client.name': 'text',
  'client.fee_percentage': 'percent',
  'client.courtesy_emails': 'email_list',
  'client.requires_po': 'bool',
  'candidate.full_name': 'full_name',
  'candidate.first_name': 'text',
  'candidate.last_name': 'text',
  'candidate.birth_date': 'date',
  'candidate.nationality': 'text',
  'candidate.main_role': 'text',
  'account_manager.name': 'text',
  'account_manager.email': 'text',
  'placement.signed_at': 'date',
  'placement.start_date': 'date',
  'placement.end_date': 'date',
  'placement.ral': 'money',
  'placement.fee_percentage': 'percent',
  'placement.fee_amount': 'money',
  'placement.fee_invoiced': 'bool',
  'invoice.number': 'text',
  'invoice.issued_at': 'date',
  'subscription.amount': 'money',
  'subscription.renewal_day': 'int',
  'subscription.started_at': 'date',
  'subscription.cancelled_at': 'date',
  extra: 'text',
  ignore: 'text',
}

/** The parser a target starts with when the user maps a column to it. */
export function defaultParserFor(t: Target): Parser {
  return DEFAULT_PARSER[t]
}

/**
 * A target change keeps the parser and its options only when the new target
 * defaults to that same parser (`placement.start_date` → `placement.end_date`
 * keeps `{ granularity: 'month' }`); any other change starts clean.
 */
export function setColumnTarget(plan: SheetPlan, index: number, target: Target): SheetPlan {
  const parser = defaultParserFor(target)
  return {
    ...plan,
    columns: plan.columns.map((column) => {
      if (column.index !== index) return column
      const keepParser = column.parser === parser
      return {
        ...column,
        target,
        parser: keepParser ? column.parser : parser,
        parser_options: keepParser ? { ...(column.parser_options ?? {}) } : {},
      }
    }),
  }
}

/**
 * A parser change keeps the current options only when the parser itself is
 * unchanged; a new parser starts from `options` (or `{}`).
 */
export function setColumnParser(
  plan: SheetPlan,
  index: number,
  parser: Parser,
  options?: Record<string, unknown>,
): SheetPlan {
  return {
    ...plan,
    columns: plan.columns.map((column) => {
      if (column.index !== index) return column
      const next = options !== undefined
        ? { ...options }
        : column.parser === parser
          ? { ...(column.parser_options ?? {}) }
          : {}
      return { ...column, parser, parser_options: next }
    }),
  }
}

/** One field of a parser's options form. */
export interface ParserOptionField {
  key: string
  label: string
  type: 'text' | 'select' | 'multiselect'
  options?: readonly string[]
  placeholder?: string
}

/**
 * Which option fields a parser accepts (the API describes them per parser;
 * this is the form's data, not a validator — the backend cleans the plan).
 */
export function parserOptionsSchema(parser: Parser): ParserOptionField[] {
  switch (parser) {
    case 'date':
      return [
        { key: 'formats', label: 'Formats to try', type: 'multiselect', options: DATE_FORMATS },
        { key: 'granularity', label: 'Granularity', type: 'select', options: ['day', 'month'] },
      ]
    case 'percent':
      return [
        { key: 'scale', label: 'Scale', type: 'select', options: ['auto', 'whole'] },
      ]
    case 'money':
      return [
        { key: 'locale', label: 'Locale', type: 'text', placeholder: 'it' },
      ]
    case 'full_name':
      return [
        { key: 'order', label: 'Name order', type: 'select', options: ['first_last', 'last_first'] },
      ]
    case 'email_list':
      return [
        { key: 'separator', label: 'Separator', type: 'text', placeholder: ';' },
      ]
    default:
      return []
  }
}

/**
 * `422` details name their sheet as `Sheet name: problem`. A sheet name may
 * be a prefix of another (`Q1` / `Q1 extra`), so the longest matching name
 * wins; a message naming no sheet goes under `''` for the alert above tabs.
 */
export function confirmErrorsBySheet(details: string[], sheetNames: string[]): Record<string, string[]> {
  const grouped: Record<string, string[]> = {}
  for (const detail of details) {
    let match = ''
    for (const name of sheetNames) {
      if (name.length > match.length && detail.startsWith(`${name}:`)) match = name
    }
    ;(grouped[match] ??= []).push(detail)
  }
  return grouped
}

/** One grid column of the preview: a source column, not a target. */
export interface PreviewColumn {
  /** Stable key by source column index, so duplicate targets stay apart. */
  key: string
  label: string
}

/** One preview row, cells keyed by the same source column key. */
export interface PreviewRow {
  index: number
  rowNumber?: number
  cells: Record<string, PreviewCell>
}

function previewKey(cell: PreviewCell, position: number): string {
  return typeof cell.index === 'number' ? `column-${cell.index}` : `position-${position}`
}

function previewLabel(cell: PreviewCell): string {
  const header = cell.header ?? cell.target ?? `Column ${cell.index ?? ''}`
  if (!cell.target || cell.target === 'extra' || cell.target === 'ignore') return header
  return `${header} → ${cell.target}`
}

/**
 * The preview grid's columns, in first-appearance order and keyed by the
 * source column index. Two columns that share a target (several `extra`
 * columns, or the same target mapped twice) each keep their own column:
 * collapsing them by target would hide the duplicate mapping.
 */
export function previewColumns(preview: PreviewCell[][]): PreviewColumn[] {
  const seen = new Set<string>()
  const columns: PreviewColumn[] = []
  for (const row of preview) {
    row.forEach((cell, position) => {
      const key = previewKey(cell, position)
      if (seen.has(key)) return
      seen.add(key)
      columns.push({ key, label: previewLabel(cell) })
    })
  }
  return columns
}

/** Preview rows with cells keyed by {@link previewColumns}' key. */
export function previewRows(preview: PreviewCell[][], rowNumbers?: number[]): PreviewRow[] {
  return preview.map((cells, index) => {
    const byColumn: Record<string, PreviewCell> = {}
    cells.forEach((cell, position) => {
      byColumn[previewKey(cell, position)] = cell
    })
    return { index, rowNumber: rowNumbers?.[index], cells: byColumn }
  })
}
