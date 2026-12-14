import type { RuleSet } from '~/types'
import { fixtureClients } from './clients'

/**
 * The seeded rule sets — one entry per CONFIGURED fixture client (the
 * ruling's list; Acme has none, Sigma's is the empty-but-configured
 * set). `db.rules` is the single source of truth for
 * `rules_configured`/`template_id` (see passthrough.ts's `decorate`);
 * a rules save is the only thing that writes here. All values literal.
 */
export const fixtureRules: RuleSet[] = [
  {
    client_id: fixtureClients[1]!.id, // Beta Srl
    configured: true,
    template_id: null,
    updated_at: '2026-11-10T09:00:00Z',
    rules: [
      { id: '00000000-0000-7000-8000-0000000000d1', type: 'billing_date', anchor: 'start_date', offset_days: 15 },
      { id: '00000000-0000-7000-8000-0000000000d2', type: 'require_external_id', key: 'crm_id', label: 'CRM id' },
      { id: '00000000-0000-7000-8000-0000000000d3', type: 'payment_terms', days: 30 },
      { id: '00000000-0000-7000-8000-0000000000d4', type: 'courtesy_copies', emails: ['amministrazione@beta.example', 'direzione@beta.example'] },
    ],
  },
  {
    client_id: fixtureClients[2]!.id, // Delta Spa
    configured: true,
    template_id: null,
    updated_at: '2026-11-11T09:00:00Z',
    rules: [{ id: '00000000-0000-7000-8000-0000000000d5', type: 'payment_terms', days: 30 }],
  },
  {
    client_id: fixtureClients[3]!.id, // Gamma Srl
    configured: true,
    template_id: null,
    updated_at: '2026-11-12T09:00:00Z',
    rules: [{ id: '00000000-0000-7000-8000-0000000000d6', type: 'courtesy_copies', emails: ['amministrazione@gamma.example'] }],
  },
  {
    client_id: fixtureClients[4]!.id, // Omega Srl
    configured: true,
    template_id: null,
    updated_at: '2026-11-13T09:00:00Z',
    rules: [{ id: '00000000-0000-7000-8000-0000000000d7', type: 'payment_terms', days: 28 }],
  },
  {
    client_id: fixtureClients[5]!.id, // Sigma Srl — "no rules" is a valid configuration
    configured: true,
    template_id: null,
    updated_at: '2026-11-14T09:00:00Z',
    rules: [],
  },
]
