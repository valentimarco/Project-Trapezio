import type { InvoiceTemplate } from '~/types'

/**
 * The two seeded invoice templates. The default one is what every
 * fixture client renders with (`template_id: null` means the default);
 * the spare one is unused, so its DELETE succeeds — the in_use guard is
 * exercised in both directions. `clients_count` is a literal, never
 * recomputed. Ids are the fixed UUIDv7-shaped literals.
 */
export const TPL_STD = '00000000-0000-7000-8000-0000000000e1'
export const TPL_ALT = '00000000-0000-7000-8000-0000000000e2'

export const fixtureTemplates: InvoiceTemplate[] = [
  {
    id: TPL_STD,
    name: 'Standard invoice',
    body_html: '<h2>Gyver Recruiting</h2><p>Invoice <span data-field="invoice.number"></span> — <span data-field="client.name"></span></p><p>Issued: <span data-field="invoice.issued_at"></span> · Due: <span data-field="invoice.due_date"></span></p><div data-block="charges"></div><p><strong>Total: <span data-field="invoice.total"></span></strong></p>',
    fields: [],
    is_default: true,
    clients_count: 6,
    created_at: '2026-11-05T09:00:00Z',
    updated_at: '2026-11-05T09:00:00Z',
  },
  {
    id: TPL_ALT,
    name: 'Compact reminder',
    body_html: '<p>Dear <span data-field="client.name"></span>, please find invoice <span data-field="invoice.number"></span> below.</p><div data-block="charges"></div><p>Reference: <span data-field="fields.crm_id"></span></p>',
    fields: [{ key: 'crm_id', label: 'CRM id', input: 'text', required: false }],
    is_default: false,
    clients_count: 0,
    created_at: '2026-11-06T09:00:00Z',
    updated_at: '2026-11-06T09:00:00Z',
  },
]
