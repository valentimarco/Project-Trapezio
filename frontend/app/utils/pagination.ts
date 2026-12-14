/**
 * Page arithmetic shared by every paged list.
 *
 * `clampPage` keeps a list on a page that exists after its total shrinks
 * (a delete, a bulk decision) or after a link points past the end.
 */

/** The last page a list of `total` rows has; page 1 when empty. */
export function lastPage(total: number, pageSize: number): number {
  return Math.max(1, Math.ceil(total / pageSize))
}

/**
 * The page a list may keep: page 1 for an empty list, the last page when the
 * current one fell past the end, 1 below the range.
 */
export function clampPage(page: number, total: number, pageSize: number): number {
  if (total <= 0) return 1
  if (page < 1) return 1
  return Math.min(page, lastPage(total, pageSize))
}
