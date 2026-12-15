import { HttpResponse, http } from 'msw'
import type { HttpHandler } from 'msw'
import { mockEmit, mockUuid7, changedEvent } from '../bridge'
import { saveDb } from '../db'
import type { MockDeps } from '../db'
import { fixtureCatalog } from '../fixtures/catalog'
import type { InvoiceTemplate, InvoiceTemplateInput, TemplateField } from '~/types'
import { renderSample } from '~/utils/templateHtml'
import { corsHeaders, errorJson, intParam, preflight } from './passthrough'

/**
 * The template fakes: CRUD over `db.templates` (the only entity the
 * user creates), the field catalogue fixture, and the preview — with an
 * `invoice_id` the fixture's pre-written HTML, without it
 * `renderSample`'s local sample render. `/catalog` and `/preview` are
 * registered before `/{id}` so the two literal path segments are not
 * eaten by the id parameter.
 */

function nowIso(): string {
  return new Date().toISOString()
}

/** `InvoiceTemplateInput`'s required fields, lightly validated (the app sends the contract shape). */
function validateTemplateInput(input: { name?: unknown; body_html?: unknown; fields?: unknown }): { field: string; rule: string; message: string }[] {
  const errors: { field: string; rule: string; message: string }[] = []
  if (typeof input?.name !== 'string' || input.name === '') errors.push({ field: 'name', rule: 'required', message: 'A name is required' })
  if (typeof input?.body_html !== 'string') errors.push({ field: 'body_html', rule: 'required', message: 'The HTML body is required' })
  if (!Array.isArray(input?.fields)) errors.push({ field: 'fields', rule: 'required', message: 'fields must be a list' })
  return errors
}

export function createTemplatesHandlers(deps: MockDeps): HttpHandler[] {
  return [
    http.get('*/invoice-templates', ({ request }) => {
      const db = deps.db()
      const url = new URL(request.url)
      const limit = intParam(url, 'limit', 50)
      const offset = intParam(url, 'offset', 0)
      const items = Object.values(db.templates)
      return HttpResponse.json({ items: items.slice(offset, offset + limit), total: items.length }, { headers: corsHeaders(request) })
    }),

    http.post('*/invoice-templates', async ({ request }) => {
      const db = deps.db()
      const input = await request.json() as InvoiceTemplateInput
      const errors = validateTemplateInput(input)
      if (errors.length > 0) return errorJson(request, 422, 'validation_failed', 'Invalid template', errors)

      const first = Object.keys(db.templates).length === 0
      const isDefault = first ? true : input.is_default === true
      if (isDefault && !first) {
        for (const t of Object.values(db.templates)) if (t.is_default) t.is_default = false
      }
      const template: InvoiceTemplate = {
        id: mockUuid7(),
        name: input.name,
        body_html: input.body_html,
        fields: input.fields as TemplateField[],
        is_default: isDefault,
        clients_count: 0,
        created_at: nowIso(),
        updated_at: nowIso(),
      }
      db.templates[template.id] = template
      saveDb(db)
      mockEmit(changedEvent('templates', [template.id]))
      return HttpResponse.json(template, { status: 201, headers: corsHeaders(request) })
    }),

    // Before `*/invoice-templates/:id`, so 'catalog' and 'preview' are not matched as ids.
    http.get('*/invoice-templates/catalog', ({ request }) => {
      return HttpResponse.json({ items: fixtureCatalog }, { headers: corsHeaders(request) })
    }),

    http.post('*/invoice-templates/preview', async ({ request }) => {
      const db = deps.db()
      const input = await request.json() as { body_html?: unknown; fields?: unknown; invoice_id?: unknown }
      if (typeof input?.body_html !== 'string') {
        return errorJson(request, 422, 'validation_failed', 'Invalid preview', [{ field: 'body_html', rule: 'required', message: 'The HTML body is required' }])
      }
      if (typeof input.invoice_id === 'string' && input.invoice_id !== '') {
        const scenario = db.scenarios[input.invoice_id]
        if (!scenario) return errorJson(request, 404, 'not_found', 'Invoice not found')
        if (!scenario.previewHtml) return errorJson(request, 404, 'not_found', 'No preview scripted for this invoice')
        return HttpResponse.json({ html: scenario.previewHtml }, { headers: corsHeaders(request) })
      }
      const fields = Array.isArray(input.fields) ? (input.fields as TemplateField[]) : []
      return HttpResponse.json({ html: renderSample(input.body_html, fixtureCatalog, fields) }, { headers: corsHeaders(request) })
    }),

    http.get('*/invoice-templates/:id', ({ request, params }) => {
      const db = deps.db()
      const template = db.templates[String(params.id ?? '')]
      if (!template) return errorJson(request, 404, 'not_found', 'Template not found')
      return HttpResponse.json(template, { headers: corsHeaders(request) })
    }),

    http.put('*/invoice-templates/:id', async ({ request, params }) => {
      const db = deps.db()
      const id = String(params.id ?? '')
      const existing = db.templates[id]
      if (!existing) return errorJson(request, 404, 'not_found', 'Template not found')
      const input = await request.json() as InvoiceTemplateInput
      const errors = validateTemplateInput(input)
      if (errors.length > 0) return errorJson(request, 422, 'validation_failed', 'Invalid template', errors)

      const isDefault = input.is_default === true ? true : input.is_default === false ? false : existing.is_default
      if (isDefault && !existing.is_default) {
        for (const t of Object.values(db.templates)) if (t.id !== id && t.is_default) t.is_default = false
      }
      db.templates[id] = {
        ...existing,
        name: input.name,
        body_html: input.body_html,
        fields: input.fields as TemplateField[],
        is_default: isDefault,
        updated_at: nowIso(),
      }
      saveDb(db)
      mockEmit(changedEvent('templates', [id]))
      return HttpResponse.json(db.templates[id], { headers: corsHeaders(request) })
    }),

    http.delete('*/invoice-templates/:id', ({ request, params }) => {
      const db = deps.db()
      const id = String(params.id ?? '')
      const template = db.templates[id]
      if (!template) return errorJson(request, 404, 'not_found', 'Template not found')

      // The default template stays; a referenced one stays, with what references it.
      if (template.is_default) {
        return errorJson(request, 409, 'in_use', 'The default template cannot be deleted')
      }
      const clients = Object.values(db.rules).filter(r => r.template_id === id).length
      const invoices = Object.values(db.scenarios).filter(s => s.current.status !== 'issued' && s.current.status !== 'paid' && s.current.template_id === id).length
      if (clients > 0 || invoices > 0) {
        const details: { resource: 'clients' | 'invoices'; count: number }[] = []
        if (clients > 0) details.push({ resource: 'clients', count: clients })
        if (invoices > 0) details.push({ resource: 'invoices', count: invoices })
        return errorJson(request, 409, 'in_use', 'This template is used by a client or an open invoice', details)
      }

      delete db.templates[id]
      saveDb(db)
      mockEmit(changedEvent('templates'))
      return new HttpResponse(null, { status: 204, headers: corsHeaders(request) })
    }),

    // ------------------------------------------------------------ preflight
    http.options('*/invoice-templates', ({ request }) => preflight(request)),
    http.options('*/invoice-templates/catalog', ({ request }) => preflight(request)),
    http.options('*/invoice-templates/preview', ({ request }) => preflight(request)),
    http.options('*/invoice-templates/:id', ({ request }) => preflight(request)),
  ]
}
