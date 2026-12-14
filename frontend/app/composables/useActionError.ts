import { useQueryCache, type EntryKey } from '@pinia/colada'
import { toValue, type MaybeRefOrGetter } from 'vue'
import { ApiError } from '~/utils/apiError'
import { qk } from '~/utils/queryKeys'
import type { StatusColor } from '~/utils/statusColor'

/**
 * The one error handler for import actions (review decisions, confirm,
 * diff, commit, cancel, delete).
 *
 * A `wrong_state` response carries the import's new status: the user sees
 * that status as a warning and the open flow refetches, so a second tab
 * that moved the import on never leaves a stale screen behind. Every other
 * error is a plain error toast and changes nothing.
 *
 * `handleActionError` takes its toast and query cache as deps so it stays
 * callable from anywhere and unit-testable; `useActionError` captures both
 * in setup and returns the bound handler Tasks 10-12 call.
 */

export interface ActionToast {
  title: string
  color: StatusColor
}

export interface ActionErrorDeps {
  toast: { add(o: ActionToast): void }
  cache: { invalidateQueries(o: { key: unknown[] }): unknown }
}

/** Shows one failed action and, for `wrong_state`, refreshes the import. */
export function handleActionError(e: unknown, importId: string, deps: ActionErrorDeps): void {
  if (e instanceof ApiError && e.ui.status) {
    deps.toast.add({ title: e.ui.message, color: 'warning' })
    deps.cache.invalidateQueries({ key: qk.imports.one(importId) })
    return
  }

  const message =
    e instanceof ApiError ? e.ui.message
      : e instanceof Error ? e.message
        : 'Something went wrong'
  deps.toast.add({ title: message, color: 'error' })
}

/** The setup-bound form: `const onError = useActionError(importId)`. */
export function useActionError(importId: MaybeRefOrGetter<string>): (e: unknown) => void {
  const toast = useToast()
  const queryCache = useQueryCache()

  return (e: unknown) => {
    handleActionError(e, toValue(importId), {
      toast,
      cache: { invalidateQueries: o => queryCache.invalidateQueries({ key: o.key as EntryKey }) },
    })
  }
}
