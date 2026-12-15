import { notificationLinkFor, type WireNotification } from './notificationKinds'

/**
 * Where a notification points in the app — the same table `routeEvent` uses
 * for its toasts, as one pure function so the inbox's list and Home's
 * timeline link every item to the place to act.
 */
export function notificationLink(n: WireNotification): string | undefined {
  return notificationLinkFor(n)
}
