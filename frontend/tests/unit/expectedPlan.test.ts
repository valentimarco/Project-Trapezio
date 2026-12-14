import { describe, expect, it } from 'vitest'
import type { PlanSheet } from '../../app/types'
import { defaultParserFor } from '../../app/utils/plan'
import { expectedPlanFor, type ExpectedSheet } from '../e2e/expectedPlan'

/**
 * The e2e plan builder maps the fixture's expected.json onto whatever the
 * backend returned for a sheet: the current plan's columns (the normal case)
 * or, when the LLM fallback left the plan empty, the header row cells from
 * `samples.head`.
 */

const expected: ExpectedSheet = {
  name: 'Closing Q1',
  role: 'records',
  header_row: 1,
  columns: {
    Account: 'account_manager.name',
    Azienda: 'client.name',
    RAL: 'placement.ral',
    Note: 'extra',
  },
}

function sheet(planColumns: PlanSheet['plan']['columns'], head: string[][] = []): PlanSheet {
  return {
    id: '11111111-1111-1111-1111-111111111111',
    sheet_index: 0,
    name: 'Closing Q1',
    role: 'records',
    header_row: 1,
    mapping_id: null,
    plan: {
      name: 'Closing Q1',
      role: 'records',
      header_row: 1,
      columns: planColumns,
    },
    plan_original: {
      name: 'Closing Q1',
      role: 'records',
      header_row: 1,
      columns: [],
    },
    plan_source: 'llm',
    samples: { head, rows: [] },
    column_stats: { fill: [], pruned: [] },
    total_rows: 10,
    preview: [],
  }
}

describe('expectedPlanFor', () => {
  it('maps the current plan columns using the expected header map', () => {
    const result = expectedPlanFor(sheet([
      { index: 0, header: 'Azienda', target: 'ignore', parser: 'text' },
      { index: 1, header: 'Account', target: 'ignore', parser: 'text' },
      { index: 2, header: 'RAL', target: 'ignore', parser: 'text' },
      { index: 3, header: 'Note', target: 'ignore', parser: 'text' },
      { index: 4, header: 'Unexpected', target: 'ignore', parser: 'text' },
    ]), expected)

    expect(result.name).toBe('Closing Q1')
    expect(result.role).toBe('records')
    expect(result.header_row).toBe(1)
    expect(result.columns).toEqual([
      { index: 0, header: 'Azienda', target: 'client.name', parser: defaultParserFor('client.name'), parser_options: {} },
      { index: 1, header: 'Account', target: 'account_manager.name', parser: defaultParserFor('account_manager.name'), parser_options: {} },
      { index: 2, header: 'RAL', target: 'placement.ral', parser: defaultParserFor('placement.ral'), parser_options: {} },
      { index: 3, header: 'Note', target: 'extra', parser: defaultParserFor('extra'), parser_options: {} },
      { index: 4, header: 'Unexpected', target: 'ignore', parser: defaultParserFor('ignore'), parser_options: {} },
    ])
  })

  it('derives the columns from samples.head when the fallback plan has no columns', () => {
    const result = expectedPlanFor(sheet([], [
      ['  ', 'Azienda', 'Account'],
      ['x', 'Acme', 'Jane Doe'],
    ]), { ...expected, header_row: 1 })

    expect(result.columns).toEqual([
      { index: 0, header: '', target: 'ignore', parser: 'text', parser_options: {} },
      { index: 1, header: 'Azienda', target: 'client.name', parser: 'text', parser_options: {} },
      { index: 2, header: 'Account', target: 'account_manager.name', parser: 'text', parser_options: {} },
    ])
  })

  it('trims padding around headers when matching and keeps exact text', () => {
    const result = expectedPlanFor(sheet([
      { index: 0, header: ' Azienda ', target: 'ignore', parser: 'text' },
      { index: 1, header: 'RAL', target: 'ignore', parser: 'text' },
    ]), expected)

    expect(result.columns.map(c => c.header)).toEqual(['Azienda', 'RAL'])
    expect(result.columns.map(c => c.target)).toEqual(['client.name', 'placement.ral'])
  })

  it('keeps a sheet not in the expected file as skip with unmapped columns ignored', () => {
    const result = expectedPlanFor(sheet([
      { index: 0, header: 'Anything', target: 'client.name', parser: 'text' },
    ]), {
      name: 'Closing Q1',
      role: 'skip',
      header_row: 0,
      columns: {},
      skip_reason: 'not in the fixture expected plan',
    })

    expect(result.role).toBe('skip')
    expect(result.header_row).toBe(0)
    expect(result.skip_reason).toBe('not in the fixture expected plan')
    expect(result.columns[0]).toMatchObject({ header: 'Anything', target: 'ignore', parser: 'text' })
  })
})
