import type { Delivery, Invoice, InvoiceCharge, MissingItem, RuleCheck } from '~/types'
import type { Scenario } from '../db'
import { fixtureClients } from './clients'
import { IMP_1, RUN_1, RUN_2 } from './runs'

/**
 * The scripted invoice scenarios (brief, Task 7's table). Every value is
 * a hand-written literal — the mock never computes an amount, a date, a
 * rule result or a status; a mutation only swaps one of these snapshots
 * in. The fixed ids keep every screen, link and test stable.
 *
 * The scenario set covers: a client without rules (Acme, blocked on
 * `client_setup`), every missing-item kind (client_setup on Acme,
 * invoice_field + owned_field on Beta), a two-line invoice (Delta, with
 * the one scripted charge add), a past send failure that retries (Gamma),
 * an issued+overdue invoice (Omega) and a paid one (Sigma). INV-R1/R2
 * are the invoices the canned billing run adds; they are NOT in the
 * default seed, only in `runCreatedScenarios`.
 */

// ------------------------------------------------------------------- ids
/** Acme's invoice (INV-A): blocked, the client has no rules. */
export const INV_A = '00000000-0000-7000-8000-000000000011'
/** Beta's invoice (INV-B): blocked, CRM id and RAL missing. */
export const INV_B = '00000000-0000-7000-8000-000000000021'
/** The run-created Beta invoice (INV-R1): blocked, RAL missing. */
export const INV_R1 = '00000000-0000-7000-8000-000000000022'
/** Delta's invoice (INV-D): ready, placement + subscription lines. */
export const INV_D = '00000000-0000-7000-8000-000000000031'
/** Gamma's invoice (INV-G): ready, a failed delivery in its past. */
export const INV_G = '00000000-0000-7000-8000-000000000041'
/** Omega's invoice (INV-O): issued and overdue. */
export const INV_O = '00000000-0000-7000-8000-000000000051'
/** Sigma's invoice (INV-S): paid. */
export const INV_S = '00000000-0000-7000-8000-000000000061'
/** The run-created Sigma invoice (INV-R2): ready. */
export const INV_R2 = '00000000-0000-7000-8000-000000000062'

/** The placements the fees bill (owned-field sources). */
export const P_A = '00000000-0000-7000-8000-0000000000a1'
export const P_B = '00000000-0000-7000-8000-0000000000a2'
export const P_D = '00000000-0000-7000-8000-0000000000a3'
export const P_G = '00000000-0000-7000-8000-0000000000a4'
export const P_B2 = '00000000-0000-7000-8000-0000000000a5' // INV-R1's placement

/** The subscriptions the subscription lines bill. */
export const SUB_D = '00000000-0000-7000-8000-0000000000b1'
export const SUB_O = '00000000-0000-7000-8000-0000000000b2'
export const SUB_S = '00000000-0000-7000-8000-0000000000b3'
export const SUB_S2 = '00000000-0000-7000-8000-0000000000b4' // INV-R2's subscription

/** The charge lines. CH_D3 exists only in Delta's afterChargeAdd snapshot. */
export const CH_A = '00000000-0000-7000-8000-0000000000c1'
export const CH_B = '00000000-0000-7000-8000-0000000000c2'
export const CH_B2 = '00000000-0000-7000-8000-0000000000c3'
export const CH_D1 = '00000000-0000-7000-8000-0000000000c4'
export const CH_D2 = '00000000-0000-7000-8000-0000000000c5'
export const CH_D3 = '00000000-0000-7000-8000-0000000000c6'
export const CH_G = '00000000-0000-7000-8000-0000000000c7'
export const CH_O = '00000000-0000-7000-8000-0000000000c8'
export const CH_S = '00000000-0000-7000-8000-0000000000c9'
export const CH_S2 = '00000000-0000-7000-8000-0000000000ca'

/** The rule block ids (see fixtures/rules.ts; the checks reference them). */
export const R_B_DATE = '00000000-0000-7000-8000-0000000000d1'
export const R_B_EXT = '00000000-0000-7000-8000-0000000000d2'
export const R_B_TERMS = '00000000-0000-7000-8000-0000000000d3'
export const R_B_CC = '00000000-0000-7000-8000-0000000000d4'

const ACME = fixtureClients[0]!
const BETA = fixtureClients[1]!
const DELTA = fixtureClients[2]!
const GAMMA = fixtureClients[3]!
const OMEGA = fixtureClients[4]!
const SIGMA = fixtureClients[5]!

// ---------------------------------------------------------- shared literals
const T_RUN = '2026-12-01T07:00:02Z' // when RUN-1 created the seed invoices
const T_CALC = '2026-12-01T07:00:03Z' // when RUN-1 finished calculating them
const T_SEND = '2026-12-14T10:00:00Z' // the scripted "today" of the send demos

const notSent: Delivery = { status: 'not_sent', to: null, cc: [], attempted_at: null, sent_at: null, error: null }

/** A full contract `Invoice` with literal defaults; each snapshot overrides what differs. */
function inv(id: string, client: { id: string; name: string }, over: Partial<Invoice>): Invoice {
  return {
    id,
    client_id: client.id,
    client_name: client.name,
    number: null,
    kind: 'placement',
    status: 'blocked',
    billing_date: null,
    due_date: null,
    period_start: null,
    period_end: null,
    po_number: null,
    template_id: null,
    fields: {},
    missing: [],
    rule_checks: [],
    delivery: notSent,
    issued_at: null,
    paid_at: null,
    overdue: false,
    notes: null,
    audit_reason: null,
    import_job_id: IMP_1,
    billing_run_id: RUN_1,
    total: '0.00',
    calculated_at: T_CALC,
    charges: [],
    created_at: T_RUN,
    updated_at: T_CALC,
    ...over,
  }
}

function charge(id: string, invoiceId: string, over: Partial<InvoiceCharge>): InvoiceCharge {
  return {
    id,
    invoice_id: invoiceId,
    placement_id: null,
    subscription_id: null,
    source: 'placement',
    description: '',
    amount: null,
    calculation: null,
    overridden: false,
    audit_reason: null,
    created_at: T_RUN,
    updated_at: T_CALC,
    ...over,
  }
}

/** One line of preview HTML per scenario — what `GET /invoices/:id/preview` serves. */
function preview(title: string, blocked: string | null, lines: [string, string][], total: string): string {
  const rows = lines.map(([d, a]) => `<tr><td>${d}</td><td>${a}</td></tr>`).join('')
  const banner = blocked ? `<p><em>${blocked}</em></p>` : ''
  return `<!doctype html><html><body style="font-family:sans-serif;max-width:720px;margin:24px auto"><h2>Gyver Recruiting</h2><p>${title}</p>${banner}<table><tr><th>Description</th><th>Amount</th></tr>${rows}</table><p><strong>Total: ${total}</strong></p></body></html>`
}

// ------------------------------------------------------------------ Acme
// New client, no rules: the only blocker is the client_setup item; the
// fee itself is already known (RAL 30000.00 × 15.00% = 4500.00).
const acmeCurrent: Invoice = inv(INV_A, ACME, {
  status: 'blocked',
  billing_date: '2026-03-01',
  missing: [{
    key: `client:${ACME.id}:rules`,
    kind: 'client_setup',
    label: 'Client billing rules are not configured',
    input: null,
    source: null,
    rule_id: null,
    current_value: null,
  }],
  rule_checks: [{ rule_id: null, type: 'client_configured', passed: false, message: 'Billing rules are not configured for this client' }],
  charges: [charge(CH_A, INV_A, {
    placement_id: P_A,
    description: 'Placement fee · Mario Rossi',
    amount: '4500.00',
    calculation: { base: '30000.00', percentage: '15.00', text: 'RAL 30000.00 × 15.00% = 4500.00' },
  })],
  total: '4500.00',
})
const acmeAfterRules: Invoice = inv(INV_A, ACME, {
  ...acmeCurrent,
  status: 'ready_for_review',
  missing: [],
  rule_checks: [{ rule_id: null, type: 'client_configured', passed: true, message: 'Billing rules are configured for this client' }],
  updated_at: '2026-12-14T09:15:00Z',
})

// ------------------------------------------------------------------ Beta
// Blocked on one invoice_field (the CRM id its rule requires) and one
// owned_field (the placement RAL); the fee line cannot be computed yet.
const betaCurrent: Invoice = inv(INV_B, BETA, {
  status: 'blocked',
  billing_date: '2026-03-16', // start 2026-03-01 + 15 days (billing_date rule)
  due_date: '2026-04-15', // projected: + 30 days (payment_terms rule)
  missing: [
    { key: 'fields.crm_id', kind: 'invoice_field', label: 'CRM id', input: 'text', source: null, rule_id: R_B_EXT, current_value: null },
    { key: `placement:${P_B}:ral`, kind: 'owned_field', label: 'RAL · Anna Bianchi', input: 'money', source: { entity: 'placement', id: P_B, field: 'ral' }, rule_id: null, current_value: null },
  ],
  rule_checks: [
    { rule_id: null, type: 'client_configured', passed: true, message: 'Billing rules are configured for this client' },
    { rule_id: R_B_DATE, type: 'billing_date', passed: true, message: 'Billing date 2026-03-16 (start 2026-03-01 + 15 days) reached' },
    { rule_id: R_B_EXT, type: 'require_external_id', passed: false, message: 'CRM id is missing' },
    { rule_id: R_B_TERMS, type: 'payment_terms', passed: true, message: 'Due 30 days after issue' },
    { rule_id: R_B_CC, type: 'courtesy_copies', passed: true, message: 'Copies to amministrazione@beta.example, direzione@beta.example' },
  ],
  charges: [charge(CH_B, INV_B, { placement_id: P_B, description: 'Placement fee · Anna Bianchi' })],
})
// The scripted fill: RAL 35000.00 × 15.00% = 5250.00, every check passed.
// `fields` stays empty here — the fill handler copies the submitted
// `fields.*` values into it (the brief's rule).
const betaAfterFill: Invoice = inv(INV_B, BETA, {
  status: 'ready_for_review',
  billing_date: '2026-03-16',
  due_date: '2026-04-15',
  fields: {},
  missing: [],
  rule_checks: [
    { rule_id: null, type: 'client_configured', passed: true, message: 'Billing rules are configured for this client' },
    { rule_id: R_B_DATE, type: 'billing_date', passed: true, message: 'Billing date 2026-03-16 (start 2026-03-01 + 15 days) reached' },
    { rule_id: R_B_EXT, type: 'require_external_id', passed: true, message: 'CRM id is present' },
    { rule_id: R_B_TERMS, type: 'payment_terms', passed: true, message: 'Due 30 days after issue' },
    { rule_id: R_B_CC, type: 'courtesy_copies', passed: true, message: 'Copies to amministrazione@beta.example, direzione@beta.example' },
  ],
  charges: [charge(CH_B, INV_B, {
    placement_id: P_B,
    description: 'Placement fee · Anna Bianchi',
    amount: '5250.00',
    calculation: { base: '35000.00', percentage: '15.00', text: 'RAL 35000.00 × 15.00% = 5250.00' },
  })],
  total: '5250.00',
  calculated_at: '2026-12-14T09:30:00Z',
  updated_at: '2026-12-14T09:30:00Z',
})
const betaQueued: Invoice = inv(INV_B, BETA, {
  ...betaAfterFill,
  fields: { crm_id: 'CRM-20931' }, // the scripted fill's value
  delivery: { status: 'queued', to: 'fatture@agency.example', cc: ['amministrazione@beta.example', 'direzione@beta.example'], attempted_at: T_SEND, sent_at: null, error: null },
  updated_at: T_SEND,
})
const betaIssued: Invoice = inv(INV_B, BETA, {
  ...betaQueued,
  status: 'issued',
  number: '2026/0042',
  issued_at: '2026-12-14T10:00:02Z',
  due_date: '2026-04-15',
  delivery: { status: 'sent', to: 'fatture@agency.example', cc: ['amministrazione@beta.example', 'direzione@beta.example'], attempted_at: T_SEND, sent_at: '2026-12-14T10:00:02Z', error: null },
  updated_at: '2026-12-14T10:00:02Z',
})

// ------------------------------------------------------------------ Delta
// Two lines (placement fee + subscription) — the one invoice whose
// charge add is scripted (a manual 200.00 line, new total 7100.00).
const deltaCurrent: Invoice = inv(INV_D, DELTA, {
  kind: 'both',
  status: 'ready_for_review',
  billing_date: '2026-03-01',
  due_date: '2026-03-31', // projected: billing date + 30 days
  rule_checks: [
    { rule_id: null, type: 'client_configured', passed: true, message: 'Billing rules are configured for this client' },
    { rule_id: '00000000-0000-7000-8000-0000000000d5', type: 'payment_terms', passed: true, message: 'Due 30 days after issue' },
  ],
  charges: [
    charge(CH_D1, INV_D, {
      placement_id: P_D,
      description: 'Placement fee · Luca Verdi',
      amount: '6600.00',
      calculation: { base: '40000.00', percentage: '16.50', text: 'RAL 40000.00 × 16.50% = 6600.00' },
    }),
    charge(CH_D2, INV_D, {
      source: 'subscription',
      subscription_id: SUB_D,
      description: 'Job board subscription · February 2026',
      amount: '300.00',
    }),
  ],
  total: '6900.00',
})
const deltaAfterChargeAdd: Invoice = inv(INV_D, DELTA, {
  ...deltaCurrent,
  charges: [
    ...deltaCurrent.charges!,
    charge(CH_D3, INV_D, {
      source: 'manual',
      description: 'Additional consulting',
      amount: '200.00',
      audit_reason: 'Client-approved extra work',
      created_at: '2026-12-14T11:15:00Z',
      updated_at: '2026-12-14T11:15:00Z',
    }),
  ],
  total: '7100.00',
  calculated_at: '2026-12-14T11:15:00Z',
  updated_at: '2026-12-14T11:15:00Z',
})
const deltaQueued: Invoice = inv(INV_D, DELTA, {
  ...deltaAfterChargeAdd,
  delivery: { status: 'queued', to: 'fatture@agency.example', cc: [], attempted_at: '2026-12-14T11:30:00Z', sent_at: null, error: null },
  updated_at: '2026-12-14T11:30:00Z',
})
const deltaIssued: Invoice = inv(INV_D, DELTA, {
  ...deltaQueued,
  status: 'issued',
  number: '2026/0044',
  issued_at: '2026-12-14T11:30:02Z',
  delivery: { status: 'sent', to: 'fatture@agency.example', cc: [], attempted_at: '2026-12-14T11:30:00Z', sent_at: '2026-12-14T11:30:02Z', error: null },
  updated_at: '2026-12-14T11:30:02Z',
})

// ------------------------------------------------------------------ Gamma
// Ready, but the last delivery failed (SMTP refused); sending retries.
const gammaCurrent: Invoice = inv(INV_G, GAMMA, {
  status: 'ready_for_review',
  billing_date: '2026-03-01',
  due_date: null, // no payment_terms block for Gamma
  delivery: { status: 'failed', to: 'fatture@agency.example', cc: ['amministrazione@gamma.example'], attempted_at: '2026-12-10T16:30:00Z', sent_at: null, error: 'SMTP refused' },
  rule_checks: [
    { rule_id: null, type: 'client_configured', passed: true, message: 'Billing rules are configured for this client' },
    { rule_id: '00000000-0000-7000-8000-0000000000d6', type: 'courtesy_copies', passed: true, message: 'Copies to amministrazione@gamma.example' },
  ],
  charges: [charge(CH_G, INV_G, {
    placement_id: P_G,
    description: 'Placement fee · Sofia Neri',
    amount: '3500.00',
    calculation: { base: '28000.00', percentage: '12.50', text: 'RAL 28000.00 × 12.50% = 3500.00' },
  })],
  total: '3500.00',
})
const gammaQueued: Invoice = inv(INV_G, GAMMA, {
  ...gammaCurrent,
  delivery: { status: 'queued', to: 'fatture@agency.example', cc: ['amministrazione@gamma.example'], attempted_at: '2026-12-14T11:00:00Z', sent_at: null, error: null },
  updated_at: '2026-12-14T11:00:00Z',
})
const gammaIssued: Invoice = inv(INV_G, GAMMA, {
  ...gammaQueued,
  status: 'issued',
  number: '2026/0043',
  issued_at: '2026-12-14T11:00:02Z',
  delivery: { status: 'sent', to: 'fatture@agency.example', cc: ['amministrazione@gamma.example'], attempted_at: '2026-12-14T11:00:00Z', sent_at: '2026-12-14T11:00:02Z', error: null },
  updated_at: '2026-12-14T11:00:02Z',
})

// ------------------------------------------------------------------ Omega
// Issued, unpaid, overdue — the flags are literals, never derived.
const omegaCurrent: Invoice = inv(INV_O, OMEGA, {
  kind: 'subscription',
  status: 'issued',
  number: '2026/0031',
  billing_date: '2026-09-01',
  due_date: '2026-10-29', // issued 2026-10-01 + 28 days
  period_start: '2026-09-01',
  period_end: '2026-09-30',
  issued_at: '2026-10-01T09:00:00Z',
  overdue: true,
  notes: 'Promised a bank transfer last week.',
  delivery: { status: 'sent', to: 'fatture@agency.example', cc: [], attempted_at: '2026-10-01T09:00:00Z', sent_at: '2026-10-01T09:00:02Z', error: null },
  rule_checks: [
    { rule_id: null, type: 'client_configured', passed: true, message: 'Billing rules are configured for this client' },
    { rule_id: '00000000-0000-7000-8000-0000000000d7', type: 'payment_terms', passed: true, message: 'Due 28 days after issue' },
  ],
  charges: [charge(CH_O, INV_O, {
    source: 'subscription',
    subscription_id: SUB_O,
    description: 'Job board subscription · September 2026',
    amount: '1200.00',
  })],
  total: '1200.00',
})

// ------------------------------------------------------------------ Sigma
// Configured with an empty rule set ("no rules" is a configuration too).
const sigmaCurrent: Invoice = inv(INV_S, SIGMA, {
  kind: 'subscription',
  status: 'paid',
  number: '2026/0018',
  billing_date: '2026-08-01',
  due_date: null, // no payment_terms block for Sigma
  period_start: '2026-08-01',
  period_end: '2026-08-31',
  issued_at: '2026-09-01T09:00:00Z',
  paid_at: '2026-09-20',
  delivery: { status: 'sent', to: 'fatture@agency.example', cc: [], attempted_at: '2026-09-01T09:00:00Z', sent_at: '2026-09-01T09:00:02Z', error: null },
  rule_checks: [{ rule_id: null, type: 'client_configured', passed: true, message: 'Billing rules are configured for this client' }],
  charges: [charge(CH_S, INV_S, {
    source: 'subscription',
    subscription_id: SUB_S,
    description: 'Job board subscription · August 2026',
    amount: '800.00',
  })],
  total: '800.00',
})

// ------------------------------------------- the canned run's new invoices
// INV-R1 (Beta): blocked, RAL missing. INV-R2 (Sigma): ready. They enter
// the db only when RUN-2 completes; no next states — a fill the fixture
// did not script answers the mock's scripted 422.
const run1Current: Invoice = inv(INV_R1, BETA, {
  status: 'blocked',
  billing_date: '2026-12-16', // start 2026-12-01 + 15 days
  due_date: '2027-01-15',
  import_job_id: null,
  billing_run_id: RUN_2,
  created_at: '2026-12-14T08:00:02Z',
  updated_at: '2026-12-14T08:00:02Z',
  calculated_at: '2026-12-14T08:00:02Z',
  missing: [{
    key: `placement:${P_B2}:ral`,
    kind: 'owned_field',
    label: 'RAL · Elisa Conti',
    input: 'money',
    source: { entity: 'placement', id: P_B2, field: 'ral' },
    rule_id: null,
    current_value: null,
  }],
  rule_checks: [
    { rule_id: null, type: 'client_configured', passed: true, message: 'Billing rules are configured for this client' },
    { rule_id: R_B_DATE, type: 'billing_date', passed: true, message: 'Billing date 2026-12-16 (start 2026-12-01 + 15 days) reached' },
    { rule_id: R_B_EXT, type: 'require_external_id', passed: true, message: 'CRM id is present' },
    { rule_id: R_B_TERMS, type: 'payment_terms', passed: true, message: 'Due 30 days after issue' },
    { rule_id: R_B_CC, type: 'courtesy_copies', passed: true, message: 'Copies to amministrazione@beta.example, direzione@beta.example' },
  ],
  charges: [charge(CH_B2, INV_R1, {
    placement_id: P_B2,
    description: 'Placement fee · Elisa Conti',
    created_at: '2026-12-14T08:00:02Z',
    updated_at: '2026-12-14T08:00:02Z',
  })],
})
const run2Current: Invoice = inv(INV_R2, SIGMA, {
  kind: 'subscription',
  status: 'ready_for_review',
  billing_date: '2026-11-01',
  period_start: '2026-11-01',
  period_end: '2026-11-30',
  import_job_id: null,
  billing_run_id: RUN_2,
  created_at: '2026-12-14T08:00:02Z',
  updated_at: '2026-12-14T08:00:02Z',
  calculated_at: '2026-12-14T08:00:02Z',
  rule_checks: [{ rule_id: null, type: 'client_configured', passed: true, message: 'Billing rules are configured for this client' }],
  charges: [charge(CH_S2, INV_R2, {
    source: 'subscription',
    subscription_id: SUB_S2,
    description: 'Job board subscription · November 2026',
    amount: '800.00',
    created_at: '2026-12-14T08:00:02Z',
    updated_at: '2026-12-14T08:00:02Z',
  })],
  total: '800.00',
})

// ------------------------------------------------------------- the set
/** The six seeded scenarios, in the fixed order the invoice list keeps. */
export const fixtureScenarios: Scenario[] = [
  {
    current: acmeCurrent,
    next: { afterRules: acmeAfterRules },
    previewHtml: preview('Invoice draft — Acme S.p.A.', 'Blocked: client billing rules are not configured.', [['Placement fee · Mario Rossi', '€ 4.500,00']], '€ 4.500,00'),
  },
  {
    current: betaCurrent,
    next: { afterFill: betaAfterFill, afterSendQueued: betaQueued, afterSend: betaIssued },
    sendOutcome: 'ok',
    previewHtml: preview('Invoice draft — Beta Srl', 'Blocked: CRM id and RAL are missing.', [['Placement fee · Anna Bianchi', '—']], '€ 0,00'),
  },
  {
    current: deltaCurrent,
    next: { afterChargeAdd: deltaAfterChargeAdd, afterSendQueued: deltaQueued, afterSend: deltaIssued },
    sendOutcome: 'ok',
    previewHtml: preview('Invoice draft — Delta Spa', null, [['Placement fee · Luca Verdi', '€ 6.600,00'], ['Job board subscription · February 2026', '€ 300,00']], '€ 6.900,00'),
  },
  {
    current: gammaCurrent,
    next: { afterSendQueued: gammaQueued, afterSend: gammaIssued },
    sendOutcome: 'ok',
    previewHtml: preview('Invoice draft — Gamma Srl', 'Last delivery failed: SMTP refused.', [['Placement fee · Sofia Neri', '€ 3.500,00']], '€ 3.500,00'),
  },
  {
    current: omegaCurrent,
    next: {},
    previewHtml: preview('Invoice 2026/0031 — Omega Srl', null, [['Job board subscription · September 2026', '€ 1.200,00']], '€ 1.200,00'),
  },
  {
    current: sigmaCurrent,
    next: {},
    previewHtml: preview('Invoice 2026/0018 — Sigma Srl', null, [['Job board subscription · August 2026', '€ 800,00']], '€ 800,00'),
  },
]

/** The two scenarios the canned billing run (RUN-2) adds when it completes. */
export const runCreatedScenarios: Scenario[] = [
  {
    current: run1Current,
    next: {},
    previewHtml: preview('Invoice draft — Beta Srl', 'Blocked: RAL is missing.', [['Placement fee · Elisa Conti', '—']], '€ 0,00'),
  },
  {
    current: run2Current,
    next: {},
    previewHtml: preview('Invoice draft — Sigma Srl', null, [['Job board subscription · November 2026', '€ 800,00']], '€ 800,00'),
  },
]
