import { Node } from '@tiptap/core'
import { Plugin, PluginKey } from '@tiptap/pm/state'

/**
 * The charges table block marker `<div data-block="charges"></div>`.
 *
 * `UEditorMentionMenu` always inserts a `mention` node when a suggestion is
 * picked; the catalogue's `charges` item is a block, so a small append
 * transaction turns a `mention` with id `charges` into this block node.
 */
export const ChargesBlock = Node.create({
  name: 'chargesBlock',
  group: 'block',
  atom: true,
  selectable: true,

  parseHTML() {
    return [{ tag: 'div[data-block="charges"]' }]
  },

  renderHTML() {
    return ['div', { 'data-block': 'charges' }]
  },

  addProseMirrorPlugins() {
    return [new Plugin({
      key: new PluginKey('chargesBlockFromMention'),
      appendTransaction(transactions, _oldState, newState) {
        if (!transactions.some(tr => tr.docChanged)) return null
        let foundPos = -1
        newState.doc.descendants((node, pos) => {
          if (foundPos === -1 && node.type.name === 'mention' && node.attrs.id === 'charges') {
            foundPos = pos
          }
        })
        if (foundPos === -1) return null
        const $pos = newState.doc.resolve(foundPos)
        const parent = $pos.parent
        const type = newState.schema.nodes.chargesBlock
        if (!type) return null
        const mentionNode = $pos.nodeAfter
        if (!mentionNode) return null
        const tr = newState.tr
        if (parent.childCount === 1) {
          tr.replaceWith($pos.before($pos.depth), $pos.after($pos.depth), type.create())
          return tr
        }
        const before = parent.content.cut(0, $pos.parentOffset)
        const after = parent.content.cut($pos.parentOffset + mentionNode.nodeSize)
        const nodes = []
        if (before.size > 0) nodes.push(parent.type.create(parent.attrs, before))
        nodes.push(type.create())
        if (after.size > 0) nodes.push(parent.type.create(parent.attrs, after))
        tr.replaceWith($pos.before($pos.depth), $pos.after($pos.depth), nodes)
        return tr
      },
    })]
  },
})
