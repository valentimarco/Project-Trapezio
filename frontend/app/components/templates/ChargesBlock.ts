import { Node } from '@tiptap/core'
import { Plugin, PluginKey, Selection, TextSelection } from '@tiptap/pm/state'

/**
 * The charges table block marker `<div data-block="charges"></div>`.
 *
 * `UEditorMentionMenu` always inserts a `mention` node when a suggestion is
 * picked; the catalogue's `charges` item is a block. A small append
 * transaction removes the typed mention and inserts the block as a
 * TOP-LEVEL block right after the enclosing top-level block, so a mention
 * inside a list item, table cell or heading never breaks that structure.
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
        if ($pos.depth < 1) return null
        const mentionNode = $pos.nodeAfter
        const type = newState.schema.nodes.chargesBlock
        if (!mentionNode || !type) return null

        // Remember where the enclosing top-level block ends in the old doc,
        // then remove the mention and map that position through the delete.
        const topLevelAfter = $pos.after(1)
        const tr = newState.tr
        tr.delete(foundPos, foundPos + mentionNode.nodeSize)
        const afterPos = tr.mapping.map(topLevelAfter)
        const block = type.create()
        tr.insert(afterPos, block)
        const insertionEnd = afterPos + block.nodeSize
        const next = tr.doc.resolve(insertionEnd).nodeAfter
        let cursorPos = insertionEnd + 1
        if (!next || !next.isTextblock) {
          const paragraphType = tr.doc.type.schema.nodes.paragraph
          if (paragraphType) {
            tr.insert(insertionEnd, paragraphType.create())
            cursorPos = insertionEnd + 1
          } else {
            tr.setSelection(Selection.near(tr.doc.resolve(insertionEnd), 1))
            return tr
          }
        }
        tr.setSelection(TextSelection.create(tr.doc, cursorPos))
        return tr
      },
    })]
  },
})
