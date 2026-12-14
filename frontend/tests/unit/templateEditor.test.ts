import { describe, expect, it } from 'vitest'
import { Editor } from '@tiptap/core'
import StarterKit from '@tiptap/starter-kit'
import { serializeFields } from '../../app/utils/templateHtml'
import { templateExtensions } from '../../app/utils/templateEditor'

function createEditor(content: string): Editor {
  return new Editor({
    extensions: [StarterKit, ...templateExtensions()],
    content,
  })
}

function setCursorAtTextEnd(editor: Editor, text: string): void {
  let target = -1
  editor.state.doc.descendants((node, pos) => {
    if (target === -1 && node.isTextblock && node.textContent === text) {
      target = pos + node.nodeSize - 1
    }
  })
  if (target === -1) throw new Error(`textblock not found: ${text}`)
  editor.commands.setTextSelection(target)
}

function insertChargesMention(editor: Editor): void {
  editor.commands.insertContent({
    type: 'mention',
    attrs: { id: 'charges', label: 'Charges table' },
  })
}

function childTypes(editor: Editor): string[] {
  const types: string[] = []
  editor.state.doc.forEach(child => types.push(child.type.name))
  return types
}

/** StarterKit's trailingNode may append a final empty paragraph after an atom block. */
function leadingChildTypes(editor: Editor, count: number): string[] {
  return childTypes(editor).slice(0, count)
}

describe('templateExtensions image round-trip', () => {
  it('keeps a data URL image through serializeFields and a fresh editor', () => {
    const src = 'data:image/png;base64,iVBORw0KGgo='
    const html = `<p><img src="${src}"></p>`
    const first = createEditor(html)
    const firstHtml = first.getHTML()
    expect(firstHtml).toContain(`src="${src}"`)
    const stored = serializeFields(firstHtml)
    expect(stored).toContain(`src="${src}"`)

    const second = createEditor(stored)
    const secondHtml = second.getHTML()
    expect(secondHtml).toContain(`src="${src}"`)
    expect(secondHtml).toContain('<img')
    expect(serializeFields(secondHtml)).toBe(stored)

    first.destroy()
    second.destroy()
  })
})

describe('ChargesBlock mention conversion', () => {
  it('converts inside a top-level paragraph: paragraph without mention, then block', () => {
    const editor = createEditor('<p>Before</p>')
    setCursorAtTextEnd(editor, 'Before')
    insertChargesMention(editor)
    expect(() => editor.state.doc.check()).not.toThrow()
    expect(leadingChildTypes(editor, 2)).toEqual(['paragraph', 'chargesBlock'])
    expect(editor.state.doc.child(0).textContent).toBe('Before')
    expect(editor.getHTML()).not.toContain('data-field="charges"')
    editor.destroy()
  })

  it('converts inside a bullet list item: list intact, block after the list', () => {
    const editor = createEditor('<ul><li><p>Item</p></li></ul>')
    setCursorAtTextEnd(editor, 'Item')
    insertChargesMention(editor)
    expect(() => editor.state.doc.check()).not.toThrow()
    expect(leadingChildTypes(editor, 2)).toEqual(['bulletList', 'chargesBlock'])
    expect(editor.state.doc.child(0).textContent).toContain('Item')
    expect(editor.getHTML()).not.toContain('data-field="charges"')
    editor.destroy()
  })

  it('converts inside a table cell: table intact, block after the table', () => {
    const editor = createEditor('<table><tbody><tr><td><p>Cell</p></td></tr></tbody></table>')
    setCursorAtTextEnd(editor, 'Cell')
    insertChargesMention(editor)
    expect(() => editor.state.doc.check()).not.toThrow()
    expect(leadingChildTypes(editor, 2)).toEqual(['table', 'chargesBlock'])
    expect(editor.state.doc.child(0).textContent).toContain('Cell')
    expect(editor.getHTML()).not.toContain('data-field="charges"')
    editor.destroy()
  })

  it('converts inside a heading: heading intact, block after the heading', () => {
    const editor = createEditor('<h1>Title</h1>')
    setCursorAtTextEnd(editor, 'Title')
    insertChargesMention(editor)
    expect(() => editor.state.doc.check()).not.toThrow()
    expect(leadingChildTypes(editor, 2)).toEqual(['heading', 'chargesBlock'])
    expect(editor.state.doc.child(0).textContent).toBe('Title')
    expect(editor.getHTML()).not.toContain('data-field="charges"')
    editor.destroy()
  })

  it('places the selection after the inserted block', () => {
    const editor = createEditor('<p>Before</p><p>After</p>')
    setCursorAtTextEnd(editor, 'Before')
    insertChargesMention(editor)
    expect(() => editor.state.doc.check()).not.toThrow()
    expect(leadingChildTypes(editor, 3)).toEqual(['paragraph', 'chargesBlock', 'paragraph'])
    const blockStart = editor.state.doc.child(0).nodeSize
    const blockEnd = blockStart + editor.state.doc.child(1).nodeSize
    expect(editor.state.selection.from).toBeGreaterThanOrEqual(blockEnd)
    editor.destroy()
  })
})
