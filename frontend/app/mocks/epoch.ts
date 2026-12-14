/**
 * The mock db's epoch, bumped by every `resetDb()`. Delayed transitions
 * (a send's 1.5 s outcome, the billing run's 800 ms / 2 s state swaps)
 * capture the epoch when they schedule their timer and no-op at fire
 * time when it changed: work queued against a db that was reset since
 * must never touch the fresh one — otherwise the "Reset mock data"
 * action mid-send flips a freshly re-seeded Gamma to `issued`, and a
 * stale run timer completes the NEXT run early (a replay after a reset
 * mints the same literal RUN-2 id).
 */

let epoch = 0

/** The epoch a delayed transition must still see at fire time to act. */
export function currentEpoch(): number {
  return epoch
}

/** Starts a new epoch — called by `resetDb()` only. */
export function bumpEpoch(): void {
  epoch++
}
