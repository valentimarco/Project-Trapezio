import { describe, expect, it } from 'vitest'
import type { TemplateField } from '../../app/types'
import {
  applySaved,
  isTemplateDirty,
  seedBaseline,
  type TemplateBaseline,
  type TemplateDraft,
} from '../../app/utils/templateDraft'
import { serializeFields } from '../../app/utils/templateHtml'

const field: TemplateField = { key: 'crm_id', label: 'CRM id', input: 'text', required: true }

function templateFrom(draft: TemplateDraft): Pick<Parameters<typeof seedBaseline>[0], 'name' | 'is_default' | 'fields' | 'body_html'> {
  return {
    name: draft.name,
    is_default: draft.is_default,
    fields: draft.fields.map(item => ({ ...item })),
    body_html: serializeFields(draft.body_html),
  }
}

describe('template draft baseline', () => {
  it('seeds a normalized baseline and clones the fields', () => {
    const source = {
      name: 'Standard',
      is_default: true,
      fields: [field],
      body_html: '<p><span data-field="client.name" class="template-field">Client name</span></p>',
    }
    const baseline = seedBaseline(source)
    expect(baseline).toEqual({
      name: 'Standard',
      is_default: true,
      fields: [field],
      body_html: '<p><span data-field="client.name"></span></p>',
    })
    baseline.fields[0]!.label = 'Changed'
    expect(source.fields[0]!.label).toBe('CRM id')
  })

  it('is not dirty for a chip-bearing live body equal to the stored markers', () => {
    const live: TemplateDraft = {
      name: 'Standard',
      is_default: false,
      fields: [field],
      body_html: '<p><span data-field="client.name" class="template-field">Client name</span></p>',
    }
    const baseline = seedBaseline(templateFrom(live))
    expect(isTemplateDirty(live, baseline)).toBe(false)
  })
})

describe('applySaved', () => {
  it('updates only the baseline and leaves the live body untouched', () => {
    const live: TemplateDraft = {
      name: 'Standard',
      is_default: false,
      fields: [field],
      body_html: '<p>Spett.le <span data-field="client.name" class="template-field">Client name</span></p>',
    }
    const baseline = seedBaseline(templateFrom(live))
    const liveBodyBefore = live.body_html

    live.name = 'Standard 2'
    expect(isTemplateDirty(live, baseline)).toBe(true)

    const response = {
      name: 'Standard 2',
      is_default: false,
      fields: [field],
      body_html: serializeFields(live.body_html),
    }
    const saved = applySaved(baseline, response)
    expect(baseline.name).toBe('Standard')
    expect(saved.name).toBe('Standard 2')
    expect(live.body_html).toBe(liveBodyBefore)
    expect(isTemplateDirty(live, saved)).toBe(false)

    live.body_html = live.body_html.replace('</p>', ' edited</p>')
    expect(isTemplateDirty(live, saved)).toBe(true)

    live.body_html = liveBodyBefore
    expect(isTemplateDirty(live, saved)).toBe(false)
  })

  it('stays dirty when the server response body differs from the live serialization', () => {
    const live: TemplateDraft = {
      name: 'Standard',
      is_default: false,
      fields: [],
      body_html: '<p>Live body</p>',
    }
    const baseline = seedBaseline(templateFrom(live))
    const normalised = applySaved(baseline, {
      name: 'Standard',
      is_default: false,
      fields: [],
      body_html: '<p>Server normalised</p>',
    })
    expect(isTemplateDirty(live, normalised)).toBe(true)

    const matching = applySaved(baseline, {
      name: 'Standard',
      is_default: false,
      fields: [],
      body_html: serializeFields(live.body_html),
    })
    expect(isTemplateDirty(live, matching)).toBe(false)
  })

  it('becomes dirty on name, default or field changes and false when reverted', () => {
    const live: TemplateDraft = {
      name: 'Standard',
      is_default: false,
      fields: [field],
      body_html: '<p>A</p>',
    }
    const baseline = seedBaseline(templateFrom(live))
    const saved: TemplateBaseline = applySaved(baseline, templateFrom(live))
    expect(isTemplateDirty(live, saved)).toBe(false)

    live.name = 'Other'
    expect(isTemplateDirty(live, saved)).toBe(true)
    live.name = 'Standard'
    expect(isTemplateDirty(live, saved)).toBe(false)

    live.is_default = true
    expect(isTemplateDirty(live, saved)).toBe(true)
    live.is_default = false
    expect(isTemplateDirty(live, saved)).toBe(false)

    live.fields = [{ ...field, label: 'CRM identifier' }]
    expect(isTemplateDirty(live, saved)).toBe(true)
    live.fields = [field]
    expect(isTemplateDirty(live, saved)).toBe(false)
  })
})
