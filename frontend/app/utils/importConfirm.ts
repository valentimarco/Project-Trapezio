/** The shared confirmation texts of the imports list and the flow header. */

export interface ImportConfirm {
  title: string
  description: string
  confirmLabel: string
  danger: true
}

/**
 * Cancelling stops the pipeline only at the next safe point: after a failed
 * partial commit (awaiting_commit with an error) clients and records already
 * created stay, so the text must not promise "nothing is committed".
 */
export function cancelImportConfirm(): ImportConfirm {
  return {
    title: 'Cancel this import?',
    description: 'The pipeline stops at the next safe point. Clients and records already created stay; the report lists what was kept.',
    confirmLabel: 'Cancel import',
    danger: true,
  }
}

/** Delete removes only the import's own tables and files. */
export function deleteImportConfirm(fileName: string): ImportConfirm {
  return {
    title: `Delete “${fileName}”?`,
    description: 'The import\'s own tables and files are removed. The records, clients, placements and invoices it already wrote stay.',
    confirmLabel: 'Delete',
    danger: true,
  }
}
