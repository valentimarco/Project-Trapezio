import { describe, expect, it } from 'vitest'
import type { Client, ImportListItem, Invoice } from '../../app/types'
import { buildNeedsYou, sourceOverflow } from '../../app/utils/needsYou'

/**
 * Task 19's Home "Needs you" model: the brief's tests verbatim plus the
 * task's rulings (failed commits as import_failed, dedupe priorities,
 * ordering, details/truncation, colours, links and old-shape tolerance).
 */

function imp(id: string, status: string, at: string, over: Partial<ImportListItem> = {}): ImportListItem {
  return {
    id,
    status,
    file_name: `${id}.xlsx`,
    file_ext: 'xlsx',
    file_size: 1024,
    error: null,
    total_rows: 0,
    processed_rows: 0,
    committed_records: 0,
    total_records: null,
    created_at: at,
    updated_at: at,
    ...over,
  } as unknown as ImportListItem
}

function cli(id: string, created: string, over: Partial<Client> = {}): Client {
  return {
    id,
    name: `Client ${id}`,
    fee_percentage: '10.00',
    billing_config: {},
    rules_configured: false,
    template_id: null,
    created_by_import_id: null,
    created_at: created,
    updated_at: created,
    ...over,
  } as unknown as Client
}

function invo(
  id: string,
  at: string,
  missing: { label?: string }[] = [],
  over: Partial<Invoice> = {},
): Invoice {
  return {
    id,
    client_id: `client-${id}`,
    client_name: `Client ${id}`,
    number: null,
    kind: 'placement',
    status: 'blocked',
    billing_date: '2026-12-01',
    due_date: '2026-12-31',
    period_start: null,
    period_end: null,
    po_number: null,
    template_id: null,
    fields: {},
    missing,
    rule_checks: [],
    delivery: { status: 'not_sent', to: null, cc: [], attempted_at: null, sent_at: null, error: null },
    issued_at: null,
    paid_at: null,
    overdue: false,
    notes: null,
    audit_reason: null,
    import_job_id: null,
    billing_run_id: null,
    total: '5250.00',
    calculated_at: null,
    created_at: at,
    updated_at: at,
    ...over,
  } as unknown as Invoice
}

function emptySources() {
  return {
    reviews: [] as ImportListItem[],
    failed: [] as ImportListItem[],
    clients: [] as Client[],
    blocked: [] as Invoice[],
    ready: [] as Invoice[],
    sendFailed: [] as Invoice[],
    overdue: [] as Invoice[],
  }
}

describe('buildNeedsYou — brief tests', () => {
  it('oldest first across sources', () => {
    const r = buildNeedsYou({
      reviews: [imp('I1', 'awaiting_commit', '2026-12-13T10:00:00Z')],
      failed: [],
      clients: [cli('C1', '2026-12-12T09:00:00Z')],
      blocked: [invo('V1', '2026-12-13T08:00:00Z', [{ label: 'CRM id' }, { label: 'RAL · Mario Rossi' }])],
      ready: [],
      sendFailed: [],
      overdue: [],
    })
    expect(r.map(x => x.id)).toEqual(['C1', 'V1', 'I1'])
    expect(r[1]).toMatchObject({ detail: 'CRM id, RAL · Mario Rossi', action: 'Fill', to: '/invoices/V1' })
    expect(r[2]).toMatchObject({ detail: 'Conflicts to decide', action: 'Open', to: '/imports/I1' })
  })

  it('send failed not duplicated as ready', () => {
    const v = invo('V2', '2026-12-13T08:00:00Z', [])
    expect(buildNeedsYou({
      reviews: [],
      failed: [],
      clients: [],
      blocked: [],
      ready: [v],
      sendFailed: [v],
      overdue: [],
    }).map(x => x.kind)).toEqual(['invoice_send_failed'])
  })
})

describe('buildNeedsYou — rulings', () => {
  it('classifies a review item with an error as import_failed', () => {
    const r = buildNeedsYou({
      ...emptySources(),
      reviews: [imp('I9', 'awaiting_commit', '2026-12-13T10:00:00Z', { error: 'commit failed: db locked' })],
    })
    expect(r).toHaveLength(1)
    expect(r[0]).toMatchObject({
      kind: 'import_failed',
      title: 'I9.xlsx',
      detail: 'commit failed: db locked',
      action: 'Open',
      to: '/imports/I9',
      color: 'error',
    })
  })

  it('dedupes imports by id and lets import_failed win over import_review', () => {
    const r = buildNeedsYou({
      ...emptySources(),
      reviews: [
        imp('I1', 'awaiting_review', '2026-12-13T08:00:00Z'),
        imp('I2', 'awaiting_matches', '2026-12-13T08:00:00Z'),
      ],
      failed: [
        imp('I1', 'failed', '2026-12-13T09:00:00Z', { error: 'pipeline exploded' }),
        imp('I2', 'failed', '2026-12-13T09:00:00Z', { error: 'commit exploded' }),
      ],
    })
    expect(r.map(x => x.id)).toEqual(['I1', 'I2'])
    expect(r.map(x => x.kind)).toEqual(['import_failed', 'import_failed'])
    expect(r[0]).toMatchObject({ detail: 'pipeline exploded', action: 'Open', to: '/imports/I1' })
    expect(r[1]).toMatchObject({ detail: 'commit exploded' })
  })

  it('dedupes an import present in both reviews (with error) and failed exactly once', () => {
    const r = buildNeedsYou({
      ...emptySources(),
      reviews: [imp('I3', 'awaiting_commit', '2026-12-13T08:00:00Z', { error: 'failed' })],
      failed: [imp('I3', 'failed', '2026-12-13T09:00:00Z', { error: 'failed' })],
    })
    expect(r).toHaveLength(1)
    expect(r[0]).toMatchObject({ kind: 'import_failed', id: 'I3', detail: 'failed' })
  })

  it('dedupes invoices by priority send_failed > blocked > overdue > ready', () => {
    const sendFailed = invo('V1', '2026-12-13T08:00:00Z', [], {
      delivery: { status: 'failed', to: null, cc: [], attempted_at: null, sent_at: null, error: 'SMTP refused' },
    })
    const blocked = invo('V1', '2026-12-13T08:00:00Z', [{ label: 'CRM id' }])
    const overdue = invo('V1', '2026-12-13T08:00:00Z', [], { overdue: true })
    const ready = invo('V1', '2026-12-13T08:00:00Z', [], { status: 'ready_for_review' })

    const all = buildNeedsYou({
      ...emptySources(),
      blocked: [blocked],
      ready: [ready],
      sendFailed: [sendFailed],
      overdue: [overdue],
    })
    expect(all.map(x => x.kind)).toEqual(['invoice_send_failed'])
    expect(all[0]).toMatchObject({ id: 'V1', detail: 'SMTP refused', action: 'Retry' })

    const blockedOverReady = buildNeedsYou({
      ...emptySources(),
      blocked: [invo('V2', '2026-12-13T08:00:00Z', [{ label: 'CRM id' }])],
      ready: [invo('V2', '2026-12-13T08:00:00Z', [])],
      overdue: [invo('V2', '2026-12-13T08:00:00Z', [], { overdue: true })],
    })
    expect(blockedOverReady.map(x => x.kind)).toEqual(['invoice_blocked'])

    const overdueOverReady = buildNeedsYou({
      ...emptySources(),
      ready: [invo('V3', '2026-12-13T08:00:00Z', [])],
      overdue: [invo('V3', '2026-12-13T08:00:00Z', [], { overdue: true })],
    })
    expect(overdueOverReady.map(x => x.kind)).toEqual(['invoice_overdue'])
  })

  it('sorts by at ascending, keeps source order on ties, invalid/missing at last', () => {
    const at = '2026-12-13T10:00:00Z'
    const tied = buildNeedsYou({
      reviews: [imp('R', 'awaiting_review', at)],
      failed: [imp('F', 'failed', at, { error: 'boom' })],
      clients: [cli('C', at)],
      blocked: [invo('B', at, [{ label: 'CRM id' }])],
      ready: [invo('RD', at, [])],
      sendFailed: [invo('SF', at, [], {
        delivery: { status: 'failed', to: null, cc: [], attempted_at: null, sent_at: null, error: 'nope' },
      })],
      overdue: [invo('OD', at, [], { overdue: true })],
    })
    expect(tied.map(x => x.kind)).toEqual([
      'import_review',
      'import_failed',
      'client_rules',
      'invoice_blocked',
      'invoice_ready',
      'invoice_send_failed',
      'invoice_overdue',
    ])

    const sorted = buildNeedsYou({
      ...emptySources(),
      reviews: [imp('MISSING', 'awaiting_review', '')],
      failed: [imp('INVALID', 'failed', 'not-a-date', { error: 'x' })],
      clients: [cli('LATE', '2026-12-13T12:00:00Z')],
      blocked: [invo('EARLY', '2026-12-13T08:00:00Z', [{ label: 'CRM id' }])],
    })
    expect(sorted.map(x => x.id)).toEqual(['EARLY', 'LATE', 'MISSING', 'INVALID'])
  })

  it('details, actions, colours, titles and links per kind', () => {
    const r = buildNeedsYou({
      reviews: [
        imp('I1', 'awaiting_review', '2026-12-13T01:00:00Z'),
        imp('I2', 'awaiting_matches', '2026-12-13T02:00:00Z'),
      ],
      failed: [],
      clients: [cli('C1', '2026-12-13T03:00:00Z')],
      blocked: [
        invo('V1', '2026-12-13T04:00:00Z', [{ label: 'CRM id' }, { label: 'RAL' }]),
        invo('V2', '2026-12-13T05:00:00Z', []),
      ],
      ready: [invo('V3', '2026-12-13T06:00:00Z', [], { status: 'ready_for_review', total: '5250.00' })],
      sendFailed: [invo('V4', '2026-12-13T07:00:00Z', [], {
        delivery: { status: 'failed', to: null, cc: [], attempted_at: null, sent_at: null, error: null },
      })],
      overdue: [invo('V5', '2026-12-13T08:00:00Z', [], { overdue: true, due_date: '2026-12-31' })],
    })
    expect(r.map(x => x.kind)).toEqual([
      'import_review',
      'import_review',
      'client_rules',
      'invoice_blocked',
      'invoice_blocked',
      'invoice_ready',
      'invoice_send_failed',
      'invoice_overdue',
    ])

    expect(r[0]).toMatchObject({
      title: 'I1.xlsx', detail: 'Plan to review', action: 'Open', to: '/imports/I1', color: 'warning', at: '2026-12-13T01:00:00Z',
    })
    expect(r[1]).toMatchObject({ title: 'I2.xlsx', detail: 'Matches to decide', color: 'warning' })
    expect(r[2]).toMatchObject({
      title: 'Client C1', detail: 'No billing rules yet', action: 'Set rules', to: '/clients/C1?tab=rules', color: 'info', at: '2026-12-13T03:00:00Z',
    })
    expect(r[3]).toMatchObject({
      title: 'Client V1', detail: 'CRM id, RAL', action: 'Fill', to: '/invoices/V1', color: 'warning', at: '2026-12-13T04:00:00Z',
    })
    expect(r[4]).toMatchObject({ detail: 'Blocked' })
    expect(r[5]).toMatchObject({
      title: 'Client V3', detail: '€ 5.250,00', action: 'Review & send', to: '/invoices/V3', color: 'primary',
    })
    expect(r[6]).toMatchObject({
      title: 'Client V4', detail: 'Sending failed', action: 'Retry', to: '/invoices/V4', color: 'error',
    })
    expect(r[7]).toMatchObject({
      title: 'Client V5', detail: 'Due 31/12/2026', action: 'Open', to: '/invoices/V5', color: 'error',
    })
  })

  it('truncates details longer than 120 characters with an ellipsis', () => {
    const longLabel = 'x'.repeat(130)
    const r = buildNeedsYou({
      ...emptySources(),
      blocked: [invo('V1', '2026-12-13T08:00:00Z', [{ label: longLabel }])],
    })
    expect(r[0]!.detail).toBe(`${'x'.repeat(120)}…`)
  })

  it('filters clients that already have rules configured', () => {
    const r = buildNeedsYou({
      ...emptySources(),
      clients: [
        cli('C1', '2026-12-13T08:00:00Z', { rules_configured: false }),
        cli('C2', '2026-12-13T09:00:00Z', { rules_configured: true }),
      ],
    })
    expect(r.map(x => x.id)).toEqual(['C1'])
  })

  it('tolerates absent fields on old-shape items without throwing', () => {
    // (sourceOverflow below tests the cap/overflow ruling.)
    const old = { id: 'OLD' } as unknown
    expect(() => buildNeedsYou({
      reviews: [old as ImportListItem],
      failed: [{ id: 'FOLD' } as ImportListItem],
      clients: [{ id: 'COLD' } as Client],
      blocked: [{ id: 'BOLD' } as Invoice],
      ready: [{ id: 'ROLD' } as Invoice],
      sendFailed: [{ id: 'SOLD' } as Invoice],
      overdue: [{ id: 'OOLD' } as Invoice],
    })).not.toThrow()
    const r = buildNeedsYou({
      reviews: [],
      failed: [],
      clients: [],
      blocked: [{ id: 'BOLD' } as Invoice],
      ready: [],
      sendFailed: [{ id: 'SOLD' } as Invoice],
      overdue: [{ id: 'OOLD' } as Invoice],
    })
    expect(r.find(x => x.id === 'BOLD')?.detail).toBe('Blocked')
    expect(r.find(x => x.id === 'SOLD')?.detail).toBe('Sending failed')
    expect(r.find(x => x.id === 'OOLD')?.detail).toBe('Due —')
  })
})

describe('sourceOverflow', () => {
  it('returns only sources whose backend total exceeds the loaded rows', () => {
    expect(sourceOverflow([
      { key: 'blocked', label: 'blocked invoices', loaded: 20, total: 32, to: '/invoices?tab=blocked' },
      { key: 'ready', label: 'invoices ready to send', loaded: 5, total: 5, to: '/invoices?tab=ready' },
      { key: 'overdue', label: 'overdue invoices', loaded: 4, total: 3, to: '/invoices?tab=overdue' },
    ])).toEqual([
      { label: 'blocked invoices', hidden: 12, to: '/invoices?tab=blocked' },
    ])
  })

  it('ignores an undefined total', () => {
    expect(sourceOverflow([
      { key: 'reviews', label: 'imports need you', loaded: 20, total: undefined, to: '/imports?tab=needs' },
      { key: 'failed', label: 'failed imports', loaded: 3, total: 9, to: '/imports?tab=failed' },
    ])).toEqual([
      { label: 'failed imports', hidden: 6, to: '/imports?tab=failed' },
    ])
  })

  it('keeps the input order for several overflowing sources', () => {
    expect(sourceOverflow([
      { key: 'blocked', label: 'blocked invoices', loaded: 20, total: 22, to: '/invoices?tab=blocked' },
      { key: 'sendFailed', label: 'invoices failed to send', loaded: 20, total: 25, to: '/invoices?delivery_status=failed' },
      { key: 'overdue', label: 'overdue invoices', loaded: 20, total: 40, to: '/invoices?tab=overdue' },
    ])).toEqual([
      { label: 'blocked invoices', hidden: 2, to: '/invoices?tab=blocked' },
      { label: 'invoices failed to send', hidden: 5, to: '/invoices?delivery_status=failed' },
      { label: 'overdue invoices', hidden: 20, to: '/invoices?tab=overdue' },
    ])
  })

  it('uses the knownTotal override for clients without rules', () => {
    expect(sourceOverflow([
      {
        key: 'clients',
        label: 'clients without rules',
        loaded: 5,
        total: 5,
        knownTotal: 8,
        to: '/clients?rules_missing=true',
      },
    ])).toEqual([
      { label: 'clients without rules', hidden: 3, to: '/clients?rules_missing=true' },
    ])
  })

  it('hides the clients overflow line when knownTotal is absent', () => {
    // The clients list total is unfiltered (all clients); subtracting the
    // filtered rows would report nonsense, so only the dashboard count can
    // produce the overflow line.
    expect(sourceOverflow([
      {
        key: 'clients',
        label: 'clients without rules',
        loaded: 5,
        total: 7,
        knownTotal: undefined,
        to: '/clients?rules_missing=true',
      },
    ])).toEqual([])
  })

  it('other sources still fall back to their list total', () => {
    expect(sourceOverflow([
      { key: 'blocked', label: 'blocked invoices', loaded: 20, total: 32, to: '/invoices?tab=blocked' },
    ])).toEqual([
      { label: 'blocked invoices', hidden: 12, to: '/invoices?tab=blocked' },
    ])
  })
})
