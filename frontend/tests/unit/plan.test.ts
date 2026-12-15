import { describe, expect, it } from 'vitest'
import type { Parser, PlanColumn, PreviewCell, SheetPlan, Target } from '../../app/types'
import {
  PARSERS,
  ROLES,
  ROLE_HELP,
  TARGETS,
  confirmErrorsBySheet,
  defaultParserFor,
  parserOptionsSchema,
  previewColumns,
  previewRows,
  setColumnParser,
  setColumnTarget,
} from '../../app/utils/plan'

/**
 * Review 1's pure helpers: the enum lists, the per-target parser defaults,
 * immutable plan edits and the `422` message split by sheet name.
 *
 * `TARGETS` is also compared against a literal copy of the generated
 * `Target` union: a regenerated spec that adds or removes a target fails
 * here instead of silently leaving the editor incomplete.
 */

function plan(columns: Partial<PlanColumn>[]): SheetPlan {
  return {
    name: 'Closing Q1',
    role: 'records',
    header_row: 1,
    columns: columns.map((column, i) => ({
      index: column.index ?? i,
      header: column.header ?? `H${i}`,
      target: column.target ?? 'extra',
      parser: column.parser ?? 'text',
      parser_options: column.parser_options ?? {},
      ...column,
    })),
  }
}

describe('TARGETS, PARSERS and ROLES', () => {
  it('TARGETS is the generated Target enum', () => {
    expect(TARGETS).toEqual([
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
    ])
  })

  it('PARSERS is the generated Parser enum', () => {
    expect(PARSERS).toEqual(['text', 'int', 'money', 'percent', 'date', 'bool', 'email_list', 'full_name'])
  })

  it('ROLES is the generated SheetRole enum', () => {
    expect(ROLES).toEqual(['records', 'continuation', 'skip'])
  })

  it('ROLE_HELP describes every role and nothing else', () => {
    expect(Object.keys(ROLE_HELP).sort()).toEqual([...ROLES].sort())
    for (const role of ROLES) {
      expect(typeof ROLE_HELP[role]).toBe('string')
      expect(ROLE_HELP[role].trim().length).toBeGreaterThan(10)
    }
    expect(new Set(ROLES.map(role => ROLE_HELP[role])).size).toBe(ROLES.length)
  })
})

describe('defaultParserFor', () => {
  it('every Target has a default parser', () => {
    for (const t of TARGETS) expect(defaultParserFor(t)).toBeTruthy()
  })

  it('maps the brief catalogue', () => {
    const expected: Record<Target, Parser> = {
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
    for (const t of TARGETS) expect(defaultParserFor(t)).toBe(expected[t])
  })
})

describe('setColumnTarget', () => {
  it('target change resets parser and options', () => {
    const p = plan([{ index: 5, header: 'RAL', target: 'extra', parser: 'text', parser_options: { x: 1 } }])
    expect(setColumnTarget(p, 5, 'placement.ral').columns[0]).toMatchObject({
      target: 'placement.ral',
      parser: 'money',
      parser_options: {},
    })
  })

  it('target change keeping parser keeps options', () => {
    const p = plan([{ index: 1, header: 'Data', target: 'placement.start_date', parser: 'date', parser_options: { granularity: 'month' } }])
    expect(setColumnTarget(p, 1, 'placement.end_date').columns[0].parser_options).toEqual({ granularity: 'month' })
  })

  it('immutability', () => {
    const col0 = { index: 0, header: 'A', target: 'client.name' as Target, parser: 'text' as Parser, parser_options: {} }
    const p = plan([col0])
    const next = setColumnTarget(p, 0, 'ignore')
    expect(p.columns[0].target).toBe(col0.target)
    expect(next).not.toBe(p)
    expect(next.columns).not.toBe(p.columns)
    expect(next.columns[0]).not.toBe(p.columns[0])
  })

  it('leaves a plan without the column untouched', () => {
    const p = plan([{ index: 0 }])
    expect(setColumnTarget(p, 9, 'ignore').columns[0].target).toBe('extra')
  })
})

describe('setColumnParser', () => {
  it('keeps options when the parser does not change', () => {
    const p = plan([{ index: 0, parser: 'date', parser_options: { granularity: 'month' } }])
    expect(setColumnParser(p, 0, 'date').columns[0].parser_options).toEqual({ granularity: 'month' })
  })

  it('clears options when the parser changes', () => {
    const p = plan([{ index: 0, parser: 'date', parser_options: { granularity: 'month' } }])
    expect(setColumnParser(p, 0, 'text').columns[0]).toMatchObject({ parser: 'text', parser_options: {} })
  })

  it('replaces options when they are given', () => {
    const p = plan([{ index: 0, parser: 'date', parser_options: { granularity: 'month' } }])
    expect(setColumnParser(p, 0, 'date', { granularity: 'day' }).columns[0].parser_options).toEqual({ granularity: 'day' })
  })

  it('is immutable', () => {
    const p = plan([{ index: 0, parser: 'text' }])
    const next = setColumnParser(p, 0, 'money', { locale: 'it' })
    expect(p.columns[0].parser).toBe('text')
    expect(p.columns[0].parser_options).toEqual({})
    expect(next.columns[0]).toMatchObject({ parser: 'money', parser_options: { locale: 'it' } })
  })
})

describe('parserOptionsSchema', () => {
  it('describes the date options and every known format', () => {
    const fields = parserOptionsSchema('date')
    expect(fields.map(f => f.key)).toEqual(['formats', 'granularity'])
    expect(fields[0]?.type).toBe('multiselect')
    expect(fields[0]?.options).toEqual([
      'excel_serial',
      'yyyy-mm-dd',
      'dd/mm/yyyy',
      'mm/yyyy',
      'month_name_it yyyy',
      'month_name_en yyyy',
    ])
    expect(fields[1]?.options).toEqual(['day', 'month'])
  })

  it('describes percent, money, full_name and email_list', () => {
    expect(parserOptionsSchema('percent').map(f => [f.key, f.options])).toEqual([['scale', ['auto', 'whole']]])
    expect(parserOptionsSchema('money').map(f => f.key)).toEqual(['locale'])
    expect(parserOptionsSchema('full_name').map(f => [f.key, f.options])).toEqual([['order', ['first_last', 'last_first']]])
    expect(parserOptionsSchema('email_list').map(f => f.key)).toEqual(['separator'])
  })

  it('every Parser is reachable and text-like parsers have no options', () => {
    for (const parser of PARSERS) {
      expect(Array.isArray(parserOptionsSchema(parser))).toBe(true)
    }
    expect(parserOptionsSchema('text')).toEqual([])
    expect(parserOptionsSchema('int')).toEqual([])
    expect(parserOptionsSchema('bool')).toEqual([])
  })
})

describe('confirmErrorsBySheet', () => {
  it('groups confirm errors by sheet name', () => {
    expect(confirmErrorsBySheet(
      ['Placement Q2: maps placement fields without a candidate', 'no records'],
      ['Closing Q1', 'Placement Q2'],
    )).toEqual({
      'Placement Q2': ['Placement Q2: maps placement fields without a candidate'],
      '': ['no records'],
    })
  })

  it('matches the longest sheet name when names are prefixes', () => {
    expect(confirmErrorsBySheet(
      ['Q1 extra: bad row', 'Q1: no header', 'Q1x: not a sheet'],
      ['Q1', 'Q1 extra'],
    )).toEqual({
      'Q1 extra': ['Q1 extra: bad row'],
      Q1: ['Q1: no header'],
      '': ['Q1x: not a sheet'],
    })
  })

  it('puts a message naming no sheet under the empty key', () => {
    expect(confirmErrorsBySheet(['no records'], ['Closing Q1'])).toEqual({ '': ['no records'] })
  })

  it('returns no groups for empty details', () => {
    expect(confirmErrorsBySheet([], ['Closing Q1'])).toEqual({})
  })

  it('needs the colon after a sheet name', () => {
    expect(confirmErrorsBySheet(['Closing Q1 has no header'], ['Closing Q1'])).toEqual({ '': ['Closing Q1 has no header'] })
  })
})

describe('previewColumns / previewRows', () => {
  const preview: PreviewCell[][] = [
    [
      { index: 0, header: 'Note A', target: 'extra', raw: 'A', value: 'A' },
      { index: 1, header: 'Note B', target: 'extra', raw: 'B', value: 'B' },
      { index: 2, header: 'Start', target: 'placement.start_date', parser: 'date', raw: '01/03/2026', value: '2026-03-01T00:00:00Z' },
      { index: 3, header: 'Start again', target: 'placement.start_date', parser: 'date', raw: '01/04/2026', value: '2026-04-01T00:00:00Z' },
      { index: 4, header: 'Ignored', target: 'ignore', raw: 'x', value: 'x' },
    ],
    [
      { index: 0, header: 'Note A', target: 'extra', raw: 'C', value: 'C' },
      { index: 1, header: 'Note B', target: 'extra', raw: 'D', value: 'D' },
      { index: 2, header: 'Start', target: 'placement.start_date', parser: 'date', raw: '01/05/2026', value: '2026-05-01T00:00:00Z' },
      { index: 3, header: 'Start again', target: 'placement.start_date', parser: 'date', raw: '01/06/2026', value: '2026-06-01T00:00:00Z' },
      { index: 4, header: 'Ignored', target: 'ignore', raw: 'y', value: 'y' },
    ],
  ]

  it('keeps a separate grid column per source column, even for the same target', () => {
    expect(previewColumns(preview)).toEqual([
      { key: 'column-0', label: 'Note A' },
      { key: 'column-1', label: 'Note B' },
      { key: 'column-2', label: 'Start → placement.start_date' },
      { key: 'column-3', label: 'Start again → placement.start_date' },
      { key: 'column-4', label: 'Ignored' },
    ])
  })

  it('looks each cell up by its own source column', () => {
    const rows = previewRows(preview, [12, 13])
    expect(rows.map(row => row.rowNumber)).toEqual([12, 13])
    expect(rows[0]?.cells['column-0']?.value).toBe('A')
    expect(rows[0]?.cells['column-1']?.value).toBe('B')
    expect(rows[0]?.cells['column-2']?.value).toBe('2026-03-01T00:00:00Z')
    expect(rows[0]?.cells['column-3']?.value).toBe('2026-04-01T00:00:00Z')
    expect(rows[1]?.cells['column-0']?.value).toBe('C')
    expect(rows[1]?.cells['column-3']?.value).toBe('2026-06-01T00:00:00Z')
  })
})
