import type { Extensions } from '@tiptap/core'
import Image from '@tiptap/extension-image'
import { Table } from '@tiptap/extension-table'
import { TableRow } from '@tiptap/extension-table-row'
import { TableHeader } from '@tiptap/extension-table-header'
import { TableCell } from '@tiptap/extension-table-cell'
import { TextAlign } from '@tiptap/extension-text-align'
import { TemplateFieldMention } from '~/components/templates/TemplateFieldMention'
import { ChargesBlock } from '~/components/templates/ChargesBlock'

/** The Image options shared by the page's `UEditor :image` prop and the tests. */
export const TEMPLATE_IMAGE_OPTIONS = { allowBase64: true }

/**
 * The URL prompt's gate: only absolute http(s) URLs are accepted. A
 * `javascript:`, `file:` or pasted `data:` URL, a relative path, blank or
 * malformed input returns null (the caller toasts and suggests uploading).
 */
export function safeImageUrl(raw: string): string | null {
  const text = raw.trim()
  if (text === '') return null
  let url: URL
  try {
    url = new URL(text)
  } catch {
    return null
  }
  if (url.protocol !== 'http:' && url.protocol !== 'https:') return null
  return text
}

/**
 * The template editor's TipTap extension list, shared by the page and the
 * editor tests. `includeImage` is false on the page because `UEditor` owns
 * its built-in Image extension through its `image` prop (configured with
 * `TEMPLATE_IMAGE_OPTIONS` there); the tests use the default list, which
 * includes the same Image configuration.
 */
export function templateExtensions(options: { includeImage?: boolean } = {}): Extensions {
  const extensions: Extensions = [
    TemplateFieldMention,
    ChargesBlock,
    Table.configure({ resizable: false }),
    TableRow,
    TableHeader,
    TableCell,
    TextAlign.configure({ types: ['heading', 'paragraph'] }),
  ]
  if (options.includeImage !== false) {
    extensions.push(Image.configure(TEMPLATE_IMAGE_OPTIONS))
  }
  return extensions
}

/**
 * The one insertion routine shared by the `{` mention menu and the catalogue
 * panel: a catalogue/custom field becomes a `mention` chip carrying its id and
 * label; the charges catalogue entry (`kind: 'block'`) becomes the charges
 * block node instead.
 */

export interface InsertableField {
  id: string
  label: string
}

export interface InsertableEditor {
  chain: () => {
    focus: () => {
      // `any` keeps this structural interface compatible with TipTap's
      // ChainedCommands `Content` union without importing TipTap here.
      // eslint-disable-next-line @typescript-eslint/no-explicit-any
      insertContent: (content: any) => { run: () => unknown }
    }
  }
}

export function insertField(
  editor: InsertableEditor,
  item: InsertableField,
  kind: 'field' | 'block' = item.id === 'charges' ? 'block' : 'field',
): void {
  if (kind === 'block') {
    editor.chain().focus().insertContent({ type: 'chargesBlock' }).run()
    return
  }
  editor.chain().focus().insertContent({
    type: 'mention',
    attrs: { id: item.id, label: item.label },
  }).run()
}
