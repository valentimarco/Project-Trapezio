import { describe, expect, it } from 'vitest'
import { Editor } from '@tiptap/core'
import StarterKit from '@tiptap/starter-kit'
import type { CatalogField, TemplateField } from '../../app/types'
import {
  bodyTooLarge,
  canRenameFieldKey,
  mentionItems,
  renderSample,
  serializeFields,
  usedFieldKeys,
  validateTemplate,
} from '../../app/utils/templateHtml'
import { ChargesBlock } from '../../app/components/templates/ChargesBlock'
import { TemplateFieldMention } from '../../app/components/templates/TemplateFieldMention'

function cat(key: string, group: CatalogField['group'], kind: CatalogField['kind'] = 'field'): CatalogField {
  return { key, label: key, group, kind, sample: `sample:${key}` }
}

const customField: TemplateField = { key: 'crm_id', label: 'CRM id', input: 'text', required: true }

describe('serializeFields', () => {
  it('stored markers are bare', () => {
    expect(serializeFields('<p>Spett.le <span data-field="client.name" class="template-field">client.name</span></p>'))
      .toBe('<p>Spett.le <span data-field="client.name"></span></p>')
  })

  it('is idempotent and handles several chips with nested formatting', () => {
    const html = '<p><strong>Spett.le <span data-field="client.name" class="template-field" data-extra="1">Client name</span></strong> and <span data-field="fields.crm_id" class="template-field">CRM id</span></p>'
    const once = serializeFields(html)
    expect(once).toBe('<p><strong>Spett.le <span data-field="client.name"></span></strong> and <span data-field="fields.crm_id"></span></p>')
    expect(serializeFields(once)).toBe(once)
  })

  it('leaves the rest of the HTML as TipTap produced it', () => {
    const html = '<h2 style="text-align: center">Title</h2><p>Body</p><div data-block="charges"></div>'
    expect(serializeFields(html)).toBe(html)
  })
})

describe('editor roundtrip', () => {
  it('editor roundtrip keeps markers', () => {
    const html = '<p>Rif: <span data-field="fields.crm_id"></span></p><div data-block="charges"></div>'
    const ed = new Editor({ extensions: [StarterKit, TemplateFieldMention, ChargesBlock], content: html })
    expect(serializeFields(ed.getHTML())).toBe(html)
  })

  it('renders chips with the template-field class and label text', () => {
    const ed = new Editor({
      extensions: [StarterKit, TemplateFieldMention, ChargesBlock],
      content: '<p>Spett.le <span data-field="client.name"></span></p>',
    })
    expect(ed.getHTML()).toContain('data-field="client.name"')
    expect(ed.getHTML()).toContain('class="template-field"')
    expect(ed.getHTML()).toContain('client.name')
    expect(serializeFields(ed.getHTML())).toBe('<p>Spett.le <span data-field="client.name"></span></p>')
    ed.destroy()
  })

  it('serialized editor output renders the sample with no stray attributes', () => {
    const html = '<p>Spett.le <strong><span data-field="client.name"></span></strong> <span data-field="fields.crm_id"></span></p><div data-block="charges"></div>'
    const ed = new Editor({ extensions: [StarterKit, TemplateFieldMention, ChargesBlock], content: html })
    const stored = serializeFields(ed.getHTML())
    const rendered = renderSample(stored, [cat('client.name', 'client')], [customField])
    expect(rendered).not.toContain('data-field')
    expect(rendered).not.toContain('template-field')
    expect(rendered).toContain('sample:client.name')
    expect(rendered).toContain('[CRM id]')
    expect(rendered).toContain('<table>')
    ed.destroy()
  })

  it('inserts a charges block through content insertion', () => {
    const ed = new Editor({ extensions: [StarterKit, TemplateFieldMention, ChargesBlock], content: '<p>x</p>' })
    ed.commands.insertContent({ type: 'chargesBlock' })
    expect(serializeFields(ed.getHTML())).toContain('<div data-block="charges"></div>')
    ed.destroy()
  })

  it('turns a charges mention picked from the menu into the block', () => {
    const ed = new Editor({ extensions: [StarterKit, TemplateFieldMention, ChargesBlock], content: '<p>Totale</p>' })
    ed.commands.focus('end')
    ed.commands.insertContent({ type: 'mention', attrs: { id: 'charges', label: 'Charges table' } })
    const html = serializeFields(ed.getHTML())
    expect(html).toContain('<div data-block="charges"></div>')
    expect(html).not.toContain('data-field="charges"')
    ed.destroy()
  })
})

describe('mentionItems', () => {
  it('mention items grouped, custom last', () => {
    const g = mentionItems([cat('client.name', 'client'), cat('invoice.number', 'invoice')], [{ key: 'crm_id', label: 'CRM id', input: 'text', required: true }])
    expect(g.at(-1)).toEqual([{ id: 'fields.crm_id', label: 'CRM id', description: 'custom' }])
  })

  it('orders groups agency, client, invoice, placement, candidate, subscription and skips empty ones', () => {
    const g = mentionItems([
      cat('candidate.full_name', 'candidate'),
      cat('charges', 'invoice', 'block'),
      cat('agency.name', 'agency'),
      cat('client.name', 'client'),
      cat('placement.start_date', 'placement'),
      cat('subscription.amount', 'subscription'),
    ], [])
    expect(g.map(group => group[0]?.description)).toEqual([
      'agency',
      'client',
      'invoice',
      'placement',
      'candidate',
      'subscription',
    ])
    expect(g[2]).toEqual([{ id: 'charges', label: 'charges', description: 'invoice' }])
  })

  it('includes block catalogue entries alongside fields', () => {
    const g = mentionItems([cat('invoice.number', 'invoice'), cat('charges', 'invoice', 'block')], [])
    expect(g).toEqual([[
      { id: 'invoice.number', label: 'invoice.number', description: 'invoice' },
      { id: 'charges', label: 'charges', description: 'invoice' },
    ]])
  })

  it('skips every group when the catalogue and custom fields are empty', () => {
    expect(mentionItems([], [])).toEqual([])
  })
})

describe('usedFieldKeys', () => {
  it('lists all data-field values deduped in order', () => {
    const html = '<p><span data-field="client.name" class="template-field">Client</span> <span data-field="fields.crm_id"></span></p><p><span data-field="client.name"></span><span data-field="invoice.total"></span></p>'
    expect(usedFieldKeys(html)).toEqual(['client.name', 'fields.crm_id', 'invoice.total'])
  })

  it('returns an empty list when there are no markers', () => {
    expect(usedFieldKeys('<p>Hello</p><div data-block="charges"></div>')).toEqual([])
  })
})

describe('canRenameFieldKey', () => {
  it('allows renaming keys for a new field', () => {
    expect(canRenameFieldKey(undefined, [])).toBe(true)
    expect(canRenameFieldKey(undefined, ['fields.crm_id'])).toBe(true)
  })

  it('allows renaming an existing field that is unused in the body', () => {
    expect(canRenameFieldKey('crm_id', ['client.name', 'fields.other'])).toBe(true)
  })

  it('forbids renaming an existing field whose fields.<key> marker is used', () => {
    expect(canRenameFieldKey('crm_id', ['fields.crm_id'])).toBe(false)
    expect(canRenameFieldKey('crm_id', ['client.name', 'fields.crm_id'])).toBe(false)
  })
})

describe('bodyTooLarge', () => {
  it('is false at exactly 2,000,000 characters', () => {
    expect(bodyTooLarge('x'.repeat(2_000_000))).toBe(false)
  })

  it('is true above 2,000,000 characters', () => {
    expect(bodyTooLarge('x'.repeat(2_000_001))).toBe(true)
  })
})

describe('validateTemplate', () => {
  const valid = {
    name: 'Standard',
    body_html: '<p>Hi</p>',
    fields: [] as TemplateField[],
  }

  it('accepts a valid template', () => {
    expect(validateTemplate(valid)).toEqual({})
  })

  it('requires a name and caps it at 200 characters', () => {
    expect(validateTemplate({ ...valid, name: '   ' }).name).toBeTruthy()
    expect(validateTemplate({ ...valid, name: 'x'.repeat(201) }).name).toBeTruthy()
    expect(validateTemplate({ ...valid, name: 'x'.repeat(200) }).name).toBeUndefined()
  })

  it('rejects a body over 2,000,000 characters with the image hint', () => {
    expect(validateTemplate({ ...valid, body_html: 'x'.repeat(2_000_001) }).body_html)
      .toBe('The template is too large (images are stored inline): remove or shrink an image')
    expect(validateTemplate({ ...valid, body_html: 'x'.repeat(2_000_000) }).body_html).toBeUndefined()
  })

  it('validates custom field keys, uniqueness and labels', () => {
    expect(validateTemplate({
      ...valid,
      fields: [{ key: 'Bad-Key', label: 'X', input: 'text', required: false }],
    }).fields).toBeTruthy()

    expect(validateTemplate({
      ...valid,
      fields: [
        { key: 'crm_id', label: 'CRM', input: 'text', required: false },
        { key: 'crm_id', label: 'CRM 2', input: 'text', required: false },
      ],
    }).fields).toBeTruthy()

    expect(validateTemplate({
      ...valid,
      fields: [{ key: 'crm_id', label: '', input: 'text', required: false }],
    }).fields).toBeTruthy()

    expect(validateTemplate({
      ...valid,
      fields: [{ key: 'crm_id', label: 'x'.repeat(101), input: 'text', required: false }],
    }).fields).toBeTruthy()

    expect(validateTemplate({
      ...valid,
      fields: [{ key: 'crm_id', label: 'x'.repeat(100), input: 'text', required: false }],
    }).fields).toBeUndefined()
  })
})
