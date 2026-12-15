import type { InvoiceTemplate } from '~/types'

/**
 * The three seeded invoice templates (the third is a showcase that uses every
 * catalogue field, the charges block and every custom-field kind). The default one is what every
 * fixture client renders with (`template_id: null` means the default);
 * the spare one is unused, so its DELETE succeeds — the in_use guard is
 * exercised in both directions. `clients_count` is a literal, never
 * recomputed. Ids are the fixed UUIDv7-shaped literals.
 */
export const TPL_STD = '00000000-0000-7000-8000-0000000000e1'
export const TPL_ALT = '00000000-0000-7000-8000-0000000000e2'
export const TPL_ALL = '00000000-0000-7000-8000-0000000000e3'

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
  },  {
    id: TPL_ALL,
    name: 'Showcase · every field',
    body_html: '<h2>Showcase: every field</h2><p>This template uses every catalogue field, the charges block and one custom field of each input kind. In the <strong>Preview</strong> below a catalogue field shows its sample value and a custom field shows <em>[its label]</em>.</p><h3>1. Agency and client</h3><table><tbody><tr><td><p>Agency name</p></td><td><p><span data-field="agency.name"></span></p></td></tr><tr><td><p>Agency logo (URL)</p></td><td><p><span data-field="agency.logo"></span></p></td></tr><tr><td><p>Client name</p></td><td><p><span data-field="client.name"></span></p></td></tr></tbody></table><h3>2. Invoice</h3><table><tbody><tr><td><p>Invoice number</p></td><td><p><span data-field="invoice.number"></span></p></td></tr><tr><td><p>Issue date</p></td><td><p><span data-field="invoice.issued_at"></span></p></td></tr><tr><td><p>Due date</p></td><td><p><span data-field="invoice.due_date"></span></p></td></tr><tr><td><p>Invoice total</p></td><td><p><span data-field="invoice.total"></span></p></td></tr></tbody></table><h3>3. Placement and candidate</h3><table><tbody><tr><td><p>Placement start date</p></td><td><p><span data-field="placement.start_date"></span></p></td></tr><tr><td><p>Candidate</p></td><td><p><span data-field="candidate.full_name"></span></p></td></tr></tbody></table><h3>4. Charges block</h3><div data-block="charges"></div><h3>5. Custom fields (one per input kind)</h3><table><tbody><tr><td><p>text, required</p></td><td><p><span data-field="fields.crm_id"></span></p></td></tr><tr><td><p>text, optional</p></td><td><p><span data-field="fields.cost_center"></span></p></td></tr><tr><td><p>email, required</p></td><td><p><span data-field="fields.accounting_email"></span></p></td></tr><tr><td><p>money, required</p></td><td><p><span data-field="fields.agreed_fee"></span></p></td></tr><tr><td><p>percent, optional</p></td><td><p><span data-field="fields.discount"></span></p></td></tr><tr><td><p>date, required</p></td><td><p><span data-field="fields.service_date"></span></p></td></tr><tr><td><p>int, optional</p></td><td><p><span data-field="fields.seats"></span></p></td></tr></tbody></table><hr><p>Payment terms: <span data-field="fields.cost_center"></span> · Contact: <span data-field="fields.accounting_email"></span></p><p><strong>Total due: <span data-field="invoice.total"></span></strong> by <span data-field="invoice.due_date"></span></p>',
    fields: [
      { key: 'crm_id', label: 'CRM id', input: 'text', required: true },
      { key: 'cost_center', label: 'Cost center', input: 'text', required: false },
      { key: 'accounting_email', label: 'Accounting email', input: 'email', required: true },
      { key: 'agreed_fee', label: 'Agreed fee', input: 'money', required: true },
      { key: 'discount', label: 'Discount', input: 'percent', required: false },
      { key: 'service_date', label: 'Service date', input: 'date', required: true },
      { key: 'seats', label: 'Seats', input: 'int', required: false },
    ],
    is_default: false,
    clients_count: 0,
    created_at: '2026-12-15T09:00:00Z',
    updated_at: '2026-12-15T09:00:00Z',
  },
]
