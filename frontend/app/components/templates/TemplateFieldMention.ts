import Mention from '@tiptap/extension-mention'

/**
 * The field marker chip: a TipTap mention node whose HTML round-trips to the
 * contract marker `<span data-field="key"></span>`. While editing it carries
 * the human label and the editor-only class; `serializeFields` strips both
 * before the HTML is stored or previewed.
 */
export const TemplateFieldMention = Mention.extend({
  name: 'mention',

  addAttributes() {
    return {
      id: {
        default: null,
        parseHTML: element => element.getAttribute('data-field') ?? element.getAttribute('data-id'),
        renderHTML: () => ({}),
      },
      label: {
        default: null,
        parseHTML: element => element.getAttribute('data-label') ?? element.getAttribute('data-field'),
        renderHTML: () => ({}),
      },
    }
  },

  parseHTML() {
    return [{
      tag: 'span[data-field]',
      getAttrs: element => {
        const field = element.getAttribute('data-field')
        return { id: field, label: element.getAttribute('data-label') ?? field }
      },
    }]
  },

  renderHTML({ node }) {
    return [
      'span',
      { 'data-field': node.attrs.id, class: 'template-field' },
      String(node.attrs.label ?? node.attrs.id ?? ''),
    ]
  },
})
