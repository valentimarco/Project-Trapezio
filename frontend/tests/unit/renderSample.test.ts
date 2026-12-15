import { describe, expect, it } from 'vitest'
import { renderSample } from '../../app/utils/templateHtml'

describe('renderSample', () => {
  it('sample render', () => {
    expect(renderSample('<p><span data-field="client.name"></span> <span data-field="fields.crm_id"></span></p>',
      [{ key: 'client.name', label: 'Client name', group: 'client', kind: 'field', sample: 'Acme S.p.A.' }], [{ key: 'crm_id', label: 'CRM id', input: 'text', required: true }]))
      .toBe('<p>Acme S.p.A. [CRM id]</p>')
  })
  it('charges block becomes sample table', () => {
    expect(renderSample('<div data-block="charges"></div>', [], [])).toBe('<table><tr><th>Description</th><th>Amount</th></tr><tr><td>Sample line</td><td>€ 1.000,00</td></tr></table>')
  })
})
