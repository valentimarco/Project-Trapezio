import { useMutation, useQueryCache, type EntryKey } from '@pinia/colada'
import { toValue, type MaybeRefOrGetter } from 'vue'
import { handleActionError, type ActionErrorDeps } from './useActionError'
import { cancelImportConfirm, deleteImportConfirm } from '~/utils/importConfirm'
import { qk } from '~/utils/queryKeys'

/** The import an action targets: the bound page import, or a row passed by the list. */
export interface ImportActionTarget {
  id: string
  fileName: string
}

/**
 * The flow header's Cancel / Delete actions, both behind the shared
 * confirmation overlay (the imports list uses the same composable for its
 * row menu). Cancel stops the pipeline (created clients and records stay);
 * Delete removes the import's own tables and then leaves the page.
 * Every failure goes through `handleActionError`, so a `wrong_state` from a
 * second tab refreshes the flow instead of showing a stale screen.
 */
export function useImportActions(
  importId?: MaybeRefOrGetter<string>,
  fileName?: MaybeRefOrGetter<string>,
) {
  const { api, unwrap } = useApi()
  const queryCache = useQueryCache()
  const toast = useToast()
  const confirm = useConfirm()
  const router = useRouter()

  function resolveTarget(input?: ImportActionTarget): ImportActionTarget {
    if (input) return input
    return {
      id: toValue(importId) ?? '',
      fileName: toValue(fileName) ?? '',
    }
  }

  const errorDeps: ActionErrorDeps = {
    toast,
    cache: {
      invalidateQueries: o => queryCache.invalidateQueries({ key: o.key as EntryKey }),
    },
  }

  function refreshImport(id: string) {
    queryCache.invalidateQueries({ key: qk.imports.one(id) as EntryKey })
    queryCache.invalidateQueries({ key: qk.imports.all as EntryKey })
    queryCache.invalidateQueries({ key: qk.dashboard as EntryKey })
  }

  const cancelMutation = useMutation({
    mutation: (target: ImportActionTarget) =>
      unwrap(api.POST('/imports/{id}/cancel', { params: { path: { id: target.id } } })),
    onSuccess: (_data, target) => {
      toast.add({ title: `“${target.fileName}” was cancelled`, color: 'neutral' })
      refreshImport(target.id)
    },
    onError: (error, target) => handleActionError(error, target.id, errorDeps),
  })

  const deleteMutation = useMutation({
    mutation: (target: ImportActionTarget) =>
      unwrap(api.DELETE('/imports/{id}', { params: { path: { id: target.id } } })),
    onSuccess: (_data, target) => {
      toast.add({ title: `“${target.fileName}” was deleted`, color: 'success' })
      queryCache.invalidateQueries({ key: qk.imports.all as EntryKey })
      queryCache.invalidateQueries({ key: qk.dashboard as EntryKey })
      void router.push('/imports')
    },
    onError: (error, target) => handleActionError(error, target.id, errorDeps),
  })

  async function cancel(input?: ImportActionTarget): Promise<void> {
    const target = resolveTarget(input)
    const confirmed = await confirm(cancelImportConfirm())
    if (confirmed) cancelMutation.mutate(target)
  }

  async function remove(input?: ImportActionTarget): Promise<void> {
    const target = resolveTarget(input)
    const confirmed = await confirm(deleteImportConfirm(target.fileName))
    if (confirmed) deleteMutation.mutate(target)
  }

  return {
    cancel,
    remove,
    cancelPending: cancelMutation.isLoading,
    deletePending: deleteMutation.isLoading,
  }
}
