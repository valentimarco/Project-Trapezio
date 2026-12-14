import type { Client } from '~/types'

/**
 * The six fixture clients of the billing scenario set (design, "Mocks").
 * Fixed ids (`00000000-0000-7000-8000-…NN`) so every screen, link and
 * snapshot can point at them; every value is a literal — the fixtures
 * compute nothing. Task 7 builds the invoice scenarios on top of these
 * clients (Acme unconfigured, Beta's fee matching its scripted
 * calculation, …) and must not rename `fixtureClients`.
 */
function client(n: number, name: string, feePercentage: string, rulesConfigured: boolean, updated: string): Client {
  return {
    id: `00000000-0000-7000-8000-${String(n).padStart(12, '0')}`,
    name,
    fee_percentage: feePercentage,
    billing_config: {},
    rules_configured: rulesConfigured,
    template_id: null,
    created_by_import_id: null,
    created_at: '2026-11-01T09:00:00Z',
    updated_at: updated,
  }
}

export const fixtureClients: Client[] = [
  client(1, 'Acme S.p.A.', '15.00', false, '2026-11-01T09:00:00Z'),
  client(2, 'Beta Srl', '15.00', true, '2026-11-01T09:05:00Z'),
  client(3, 'Delta Spa', '16.50', true, '2026-11-01T09:10:00Z'),
  client(4, 'Gamma Srl', '12.50', true, '2026-11-01T09:15:00Z'),
  client(5, 'Omega Srl', '18.00', true, '2026-11-01T09:20:00Z'),
  client(6, 'Sigma Srl', '10.00', true, '2026-11-01T09:25:00Z'),
]
