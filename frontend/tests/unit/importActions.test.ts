import { describe, expect, it } from 'vitest'
import { cancelImportConfirm, deleteImportConfirm } from '../../app/utils/importConfirm'

describe('import confirmation text', () => {
  it('cancel warns that created clients and records stay, and is a danger action', () => {
    expect(cancelImportConfirm()).toEqual({
      title: 'Cancel this import?',
      description: 'The pipeline stops at the next safe point. Clients and records already created stay; the report lists what was kept.',
      confirmLabel: 'Cancel import',
      danger: true,
    })
  })

  it('delete keeps the existing wording with the file name', () => {
    expect(deleteImportConfirm('best.xlsx')).toEqual({
      title: 'Delete “best.xlsx”?',
      description: 'The import\'s own tables and files are removed. The records, clients, placements and invoices it already wrote stay.',
      confirmLabel: 'Delete',
      danger: true,
    })
  })
})
