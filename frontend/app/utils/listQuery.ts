/**
 * URL-query helpers shared by the list pages (clients, invoices,
 * candidates). Removing a filter key deletes it instead of setting it to
 * `undefined`, so unrelated keys (`?edit=`) survive untouched.
 */
export function clearedQuery(
  query: Record<string, unknown>,
  keys: readonly string[],
): Record<string, unknown> {
  const next: Record<string, unknown> = { ...query }
  for (const key of keys) delete next[key]
  return next
}
