import type { CatalogField } from '~/types'

/**
 * The template field catalogue `GET /invoice-templates/catalog` serves —
 * exactly the brief's list. `sample` is what `renderSample`
 * (app/utils/templateHtml.ts) substitutes for the marker in the local
 * preview; the `charges` block is the div the renderer expands.
 */
export const fixtureCatalog: CatalogField[] = [
  { key: 'agency.name', label: 'Agency name', group: 'agency', kind: 'field', sample: 'Gyver Recruiting' },
  { key: 'agency.logo', label: 'Agency logo', group: 'agency', kind: 'field', sample: 'https://gyver.example/logo.png' },
  { key: 'client.name', label: 'Client name', group: 'client', kind: 'field', sample: 'Acme S.p.A.' },
  { key: 'invoice.number', label: 'Invoice number', group: 'invoice', kind: 'field', sample: '2026/0042' },
  { key: 'invoice.issued_at', label: 'Issue date', group: 'invoice', kind: 'field', sample: '2026-03-16' },
  { key: 'invoice.due_date', label: 'Due date', group: 'invoice', kind: 'field', sample: '2026-04-15' },
  { key: 'invoice.total', label: 'Invoice total', group: 'invoice', kind: 'field', sample: '€ 5.250,00' },
  { key: 'placement.start_date', label: 'Placement start date', group: 'placement', kind: 'field', sample: '2026-03-01' },
  { key: 'candidate.full_name', label: 'Candidate', group: 'candidate', kind: 'field', sample: 'Anna Bianchi' },
  { key: 'charges', label: 'Charges table', group: 'invoice', kind: 'block', sample: 'The invoice charges table' },
]
