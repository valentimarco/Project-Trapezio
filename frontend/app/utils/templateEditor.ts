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
