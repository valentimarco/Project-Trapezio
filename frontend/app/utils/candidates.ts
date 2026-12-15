import { ApiError } from './apiError'
import type { StatusColor } from './statusColor'

export interface EditLoadOutcome {
  title: string
  color: StatusColor
  close: boolean
}

/**
 * What the candidates page does when loading the `?edit=<id>` candidate
 * fails: a 404 keeps the friendly wording, any other failure shows the
 * server's message. Every failure toasts and closes/clears the slideover
 * instead of leaving it loading forever.
 */
export function editLoadOutcome(error: unknown): EditLoadOutcome | null {
  if (error === null || error === undefined) return null
  if (error instanceof ApiError) {
    if (error.status === 404) {
      return { title: 'Candidate not found', color: 'error', close: true }
    }
    return { title: error.ui.message, color: 'error', close: true }
  }
  if (error instanceof Error) {
    return { title: error.message, color: 'error', close: true }
  }
  return { title: 'The request failed', color: 'error', close: true }
}

/**
 * A candidate the import flow would flag: no first name, last name or role.
 * The list API has no filter for it, so the candidates page applies this to
 * the loaded page only.
 */
export function isIncompleteCandidate(
  candidate: { first_name?: string | null; last_name?: string | null; role?: string | null },
): boolean {
  const blank = (value: string | null | undefined) => value === null || value === undefined || value.trim() === ''
  return blank(candidate.first_name) || blank(candidate.last_name) || blank(candidate.role)
}
