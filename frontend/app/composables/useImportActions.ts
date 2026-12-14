import { useMutation, useQueryCache, type EntryKey } from '@pinia/colada'
import { toValue, type MaybeRefOrGetter } from 'vue'
import { useActionError } from './useActionError'
import { qk } from '~/utils/queryKeys'

/**
 * The flow header's Cancel / Delete actions, both behind the shared
 * confirmation overlay. Cancel stops the pipeline (kept rows stay);
 * Delete removes the import's own tables and then leaves the page.
 * Every failure goes through `useActionError`, so a `wrong_state` from a
 * second tab refreshes the flow instead of showing a stale screen.
 */
export function useImportActions(
  importId: MaybeRefOrGetter<string>,
  fileName: MaybeRefOrGetter<string>,
) {
  const { api, unwrap } = useApi()
  const queryCache = useQueryCache()
  const toast = useToast()
  const confirm = useConfirm()
  const router = useRouter()
  const onActionError = useActionError(importId)

  const id = () => toValue(importId)

  function refreshImport() {
    queryCache.invalidateQueries({ key: qk.imports.one(id()) as EntryKey })
    queryCache.invalidateQueries({ key: qk.imports.all as EntryKey })
    queryCache.invalidateQueries({ key: qk.dashboard as EntryKey })
  }

  const cancelMutation = useMutation({
    mutation: () => unwrap(api.POST('/imports/{id}/cancel', { params: { path: { id: id() } } })),
    onSuccess: () => {
      toast.add({ title: `“${toValue(fileName)}” was cancelled`, color: 'neutral' })
      refreshImport()
    },
    onError: onActionError,
  })

  const deleteMutation = useMutation({
    mutation: () => unwrap(api.DELETE('/imports/{id}', { params: { path: { id: id() } } })),
    onSuccess: () => {
      toast.add({ title: `“${toValue(fileName)}” was deleted`, color: 'success' })
      queryCache.invalidateQueries({ key: qk.imports.all as EntryKey })
      queryCache.invalidateQueries({ key: qk.dashboard as EntryKey })
      void router.push('/imports')
    },
    onError: onActionError,
  })

  async function cancel(): Promise<void> {
    const confirmed = await confirm({
      title: `Cancel “${toValue(fileName)}”?`,
      description: 'The pipeline stops at the next safe point. Rows already processed are kept for review; nothing is committed.',
      confirmLabel: 'Cancel import',
    })
    if (confirmed) cancelMutation.mutate()
  }

  async function remove(): Promise<void> {
    const confirmed = await confirm({
      title: `Delete “${toValue(fileName)}”?`,
      description: 'The import\'s own tables and files are removed. The records, clients, placements and invoices it already wrote stay.',
      confirmLabel: 'Delete',
      danger: true,
    })
    if (confirmed) deleteMutation.mutate()
  }

  return {
    cancel,
    remove,
    cancelPending: cancelMutation.isLoading,
    deletePending: deleteMutation.isLoading,
  }
}
