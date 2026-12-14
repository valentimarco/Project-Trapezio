import { describe, expect, it } from 'vitest'
import { Editor } from '@tiptap/core'
import { TextSelection } from '@tiptap/pm/state'
import StarterKit from '@tiptap/starter-kit'
import { serializeFields } from '../../app/utils/templateHtml'
import { safeImageUrl, templateExtensions } from '../../app/utils/templateEditor'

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

describe('safeImageUrl', () => {
  it('accepts trimmed http and https URLs', () => {
    expect(safeImageUrl('https://cdn.example.com/logo.png')).toBe('https://cdn.example.com/logo.png')
    expect(safeImageUrl('  http://example.com/a.png  ')).toBe('http://example.com/a.png')
  })

  it('rejects every other scheme, relative and blank input', () => {
    expect(safeImageUrl('javascript:alert(1)')).toBeNull()
    expect(safeImageUrl('file:///etc/passwd')).toBeNull()
    expect(safeImageUrl('data:image/png;base64,iVBORw0KGgo=')).toBeNull()
    expect(safeImageUrl('/images/logo.png')).toBeNull()
    expect(safeImageUrl('example.com/logo.png')).toBeNull()
    expect(safeImageUrl('')).toBeNull()
    expect(safeImageUrl('   ')).toBeNull()
    expect(safeImageUrl('https://')).toBeNull()
  })
})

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

  it('places the selection at the start of a following paragraph', () => {
    const editor = createEditor('<p>Before</p><p>After</p>')
    setCursorAtTextEnd(editor, 'Before')
    insertChargesMention(editor)
    expect(() => editor.state.doc.check()).not.toThrow()
    expect(leadingChildTypes(editor, 3)).toEqual(['paragraph', 'chargesBlock', 'paragraph'])
    const blockEnd = editor.state.doc.child(0).nodeSize + editor.state.doc.child(1).nodeSize
    expect(editor.state.selection).toBeInstanceOf(TextSelection)
    expect(editor.state.selection.from).toBe(blockEnd + 1)
    expect(editor.state.selection.$from.parent.textContent).toBe('After')
    editor.commands.insertContent('x')
    expect(editor.getHTML()).toBe('<p>Before</p><div data-block="charges"></div><p>xAfter</p>')
    expect(() => editor.state.doc.check()).not.toThrow()
    editor.destroy()
  })

  it('adds a text paragraph after the block when the mention is in the last top-level paragraph', () => {
    const editor = createEditor('<p>Before</p>')
    setCursorAtTextEnd(editor, 'Before')
    insertChargesMention(editor)
    expect(() => editor.state.doc.check()).not.toThrow()
    expect(childTypes(editor)).toEqual(['paragraph', 'chargesBlock', 'paragraph'])
    expect(editor.state.selection).toBeInstanceOf(TextSelection)
    expect(editor.state.selection.$from.parent.type.name).toBe('paragraph')
    expect(editor.state.selection.$from.parent.content.size).toBe(0)
    expect(editor.state.doc.child(2).content.size).toBe(0)

    editor.commands.insertContent('x')
    expect(editor.getHTML()).toBe('<p>Before</p><div data-block="charges"></div><p>x</p>')
    expect(() => editor.state.doc.check()).not.toThrow()
    editor.destroy()
  })

  it('adds a text paragraph after the block when the mention is in a final list item', () => {
    const editor = createEditor('<ul><li><p>Item</p></li></ul>')
    setCursorAtTextEnd(editor, 'Item')
    insertChargesMention(editor)
    expect(() => editor.state.doc.check()).not.toThrow()
    expect(childTypes(editor)).toEqual(['bulletList', 'chargesBlock', 'paragraph'])
    expect(editor.state.selection).toBeInstanceOf(TextSelection)
    expect(editor.state.selection.$from.parent.type.name).toBe('paragraph')
    expect(editor.state.selection.$from.parent.content.size).toBe(0)

    editor.commands.insertContent('x')
    expect(editor.getHTML()).toBe('<ul><li><p>Item</p></li></ul><div data-block="charges"></div><p>x</p>')
    expect(() => editor.state.doc.check()).not.toThrow()
    editor.destroy()
  })

  it('restores the original document, mention included, in one undo step', () => {
    const original = '<p>Spett.le <span data-field="client.name"></span> Before</p>'
    const editor = createEditor(original)
    editor.commands.focus('end')
    insertChargesMention(editor)
    expect(editor.getHTML()).toContain('<div data-block="charges"></div>')
    expect(editor.getHTML()).not.toContain('data-field="charges"')

    editor.commands.undo()
    expect(serializeFields(editor.getHTML())).toBe(original)
    expect(editor.getHTML()).toContain('data-field="client.name"')
    expect(editor.getHTML()).not.toContain('data-block="charges"')
    editor.destroy()
  })
})
