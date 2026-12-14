import type { InvoiceTemplate, TemplateField } from '~/types'
import { serializeFields } from '~/utils/templateHtml'

/**
 * The template editor draft's baseline helpers.
 *
 * The live draft (the form kept in the editor) is seeded once from the
 * server; after a save only the baseline changes (`applySaved`) so the live
 * body stays untouched and the editor never resets the document or its undo
 * history. A server-normalised response whose body differs from the live
 * serialization becomes the new baseline, leaving the draft dirty until the
 * user's live body matches it again.
 */
export interface TemplateDraftFields {
  name: string
  is_default: boolean
  fields: TemplateField[]
  body_html: string
}

export type TemplateDraft = TemplateDraftFields
export type TemplateBaseline = TemplateDraftFields

export type TemplateSource = Pick<InvoiceTemplate, 'name' | 'is_default' | 'fields' | 'body_html'>

function cloneFields(fields: TemplateField[]): TemplateField[] {
  return fields.map(field => ({ ...field }))
}

/** The baseline for a server template: the stored body is normalized to bare markers. */
export function seedBaseline(template: TemplateSource): TemplateBaseline {
  return {
    name: template.name,
    is_default: template.is_default,
    fields: cloneFields(template.fields),
    body_html: serializeFields(template.body_html),
  }
}

/**
 * The baseline after a successful save: only the baseline moves to the
 * server response. The live draft/editor content is never replaced here.
 */
export function applySaved(_baseline: TemplateBaseline, response: TemplateSource): TemplateBaseline {
  return seedBaseline(response)
}

/** Whether the live draft differs from its baseline (chip text/classes are ignored). */
export function isTemplateDirty(current: TemplateDraft, baseline: TemplateBaseline): boolean {
  return current.name !== baseline.name
    || current.is_default !== baseline.is_default
    || JSON.stringify(current.fields) !== JSON.stringify(baseline.fields)
    || serializeFields(current.body_html) !== serializeFields(baseline.body_html)
}
