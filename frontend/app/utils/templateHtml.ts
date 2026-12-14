import type { CatalogField, TemplateField } from '~/types'

/**
 * The template sample renderer — plain text substitution, no DOM, no
 * computation. Task 7's `POST /invoice-templates/preview` (without an
 * `invoice_id`) uses it; Task 18's editor reuses it for the local
 * preview. Each `<span data-field="k"></span>` becomes the catalogue
 * `sample` of `k`, or `[label]` for a `fields.<key>` custom field; the
 * `<div data-block="charges"></div>` becomes the fixed sample table.
 */

const CHARGES_SAMPLE_TABLE = '<table><tr><th>Description</th><th>Amount</th></tr><tr><td>Sample line</td><td>€ 1.000,00</td></tr></table>'

/** The marker the contract documents; an unknown key keeps its marker (the editor shows what it does not know). */
const FIELD_MARKER = /<span data-field="([^"]*)"><\/span>/g
const CHARGES_BLOCK = '<div data-block="charges"></div>'

export function renderSample(html: string, catalog: CatalogField[], custom: TemplateField[]): string {
  return html
    .replaceAll(CHARGES_BLOCK, CHARGES_SAMPLE_TABLE)
    .replace(FIELD_MARKER, (_, key: string) => {
      if (key.startsWith('fields.')) {
        const field = custom.find(f => f.key === key.slice('fields.'.length))
        return field ? `[${field.label}]` : `<span data-field="${key}"></span>`
      }
      const entry = catalog.find(c => c.key === key)
      return entry ? entry.sample : `<span data-field="${key}"></span>`
    })
}
