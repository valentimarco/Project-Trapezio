import type { EditorMentionMenuItem } from '@nuxt/ui'
import type { CatalogField, TemplateField } from '~/types'

/**
 * The template sample renderer and the storage-marker helpers — plain text
 * substitution, no DOM in the renderer, no computation. Task 7's
 * `POST /invoice-templates/preview` (without an `invoice_id`) uses
 * `renderSample`; Task 18's editor uses it for the local preview and
 * `serializeFields` to turn the editor's chips back into the contract's bare
 * markers. Each `<span data-field="k"></span>` becomes the catalogue `sample`
 * of `k`, or `[label]` for a `fields.<key>` custom field; the
 * `<div data-block="charges"></div>` becomes the fixed sample table.
 */

const CHARGES_SAMPLE_TABLE = '<table><tr><th>Description</th><th>Amount</th></tr><tr><td>Sample line</td><td>€ 1.000,00</td></tr></table>'

/** The marker the contract documents; an unknown key keeps its marker (the editor shows what it does not know). */
const FIELD_MARKER = /<span data-field="([^"]*)"><\/span>/g
const CHARGES_BLOCK = '<div data-block="charges"></div>'

const MAX_BODY_LENGTH = 2_000_000
const FIELD_KEY_PATTERN = /^[a-z][a-z0-9_]{0,39}$/
const GROUP_ORDER: CatalogField['group'][] = ['agency', 'client', 'invoice', 'placement', 'candidate', 'subscription']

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

function parseBody(html: string): Document {
  return new DOMParser().parseFromString(`<!doctype html><body>${html}</body>`, 'text/html')
}

/**
 * Turns the editor's field chips into the contract markers: every
 * `span[data-field]` becomes exactly `<span data-field="k"></span>` (no
 * class, no label text, no other attributes). Everything else stays as
 * TipTap produced it. Idempotent.
 */
export function serializeFields(html: string): string {
  const doc = parseBody(html)
  for (const span of Array.from(doc.querySelectorAll('span[data-field]'))) {
    const key = span.getAttribute('data-field') ?? ''
    for (const attr of Array.from(span.attributes)) span.removeAttribute(attr.name)
    span.setAttribute('data-field', key)
    span.textContent = ''
  }
  return doc.body.innerHTML
}

/**
 * The `{` mention menu's groups: catalogue fields grouped by `group` in the
 * contract's order (blocks too), then the template's custom fields last as
 * one `custom` group. Empty groups are skipped.
 */
export function mentionItems(catalog: CatalogField[], custom: TemplateField[]): EditorMentionMenuItem[][] {
  const groups: EditorMentionMenuItem[][] = []
  for (const group of GROUP_ORDER) {
    const entries = catalog.filter(entry => entry.group === group)
    if (entries.length === 0) continue
    groups.push(entries.map(entry => ({
      id: entry.key,
      label: entry.label,
      description: group,
    })))
  }
  if (custom.length > 0) {
    groups.push(custom.map(field => ({
      id: `fields.${field.key}`,
      label: field.label,
      description: 'custom',
    })))
  }
  return groups
}

/** All `data-field` values in the body, deduplicated, in document order. */
export function usedFieldKeys(html: string): string[] {
  const doc = parseBody(html)
  const keys: string[] = []
  for (const element of Array.from(doc.querySelectorAll('[data-field]'))) {
    const key = element.getAttribute('data-field')
    if (key !== null && key !== '' && !keys.includes(key)) keys.push(key)
  }
  return keys
}

/**
 * Whether a custom field's key may be renamed. A new field is always
 * editable; an existing field whose `fields.<key>` marker is still in the
 * body must keep its key (renaming it would orphan the marker).
 */
export function canRenameFieldKey(originalKey: string | undefined, usedKeys: string[]): boolean {
  if (!originalKey) return true
  return !usedKeys.includes(`fields.${originalKey}`)
}

/** Whether the HTML body exceeds the contract's 2,000,000-character cap. */
export function bodyTooLarge(html: string): boolean {
  return html.length > MAX_BODY_LENGTH
}

/** The client-side pre-check of `InvoiceTemplateInput`; the server stays authoritative. */
export function validateTemplate(input: { name: string; body_html: string; fields: TemplateField[] }): Record<string, string> {
  const errors: Record<string, string> = {}
  const name = input.name ?? ''
  if (name.trim() === '') errors.name = 'A name is required'
  else if (name.length > 200) errors.name = 'The name must be at most 200 characters'

  const body = input.body_html ?? ''
  if (typeof input.body_html !== 'string') errors.body_html = 'The HTML body is required'
  else if (bodyTooLarge(body)) errors.body_html = 'The template is too large (images are stored inline): remove or shrink an image'

  const fieldErrors: string[] = []
  const seen = new Set<string>()
  for (const field of input.fields ?? []) {
    const key = field.key ?? ''
    const label = field.label ?? ''
    if (!FIELD_KEY_PATTERN.test(key)) {
      fieldErrors.push(`Field key “${key}” must start with a lowercase letter and use only lowercase letters, digits and underscores (max 40 characters).`)
    } else if (seen.has(key)) {
      fieldErrors.push(`Field key “${key}” is already used.`)
    }
    if (key !== '') seen.add(key)
    if (label.trim() === '') fieldErrors.push('A custom field label is required.')
    else if (label.length > 100) fieldErrors.push(`Field label “${label.slice(0, 20)}…” must be at most 100 characters.`)
  }
  if (fieldErrors.length > 0) errors.fields = fieldErrors.join(' ')
  return errors
}
