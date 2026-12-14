import type { WireNotification } from './eventRouting'

function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === 'object' && v !== null
}

/** The notification's payload, whatever its kind, as a plain record. */
function payloadOf(n: WireNotification): Record<string, unknown> {
  return isRecord(n.payload) ? n.payload as Record<string, unknown> : {}
}

/**
 * Where a notification points in the app — the same derivation `routeEvent`
 * uses for its toasts, as one pure function so the inbox's list can link
 * every item to the place to act:
 *
 * - an import's kinds (review/matches/conflicts/completed/failed/commit
 *   failed/duplicate, and a stage change) → that import;
 * - invoice kinds → the invoice the payload names, else the invoice list;
 * - billing runs → the invoices page;
 * - `clients_created` → the clients still without rules.
 *
 * The parameter is the wire shape (`WireNotification`: a `Notification`
 * whose `kind` may also come from the billing spec), because the inbox
 * serves both. A kind whose target is missing has nowhere to go:
 * `undefined`.
 */
export function notificationLink(n: WireNotification): string | undefined {
  const p = payloadOf(n)

  switch (n.kind) {
    // A stage change names its import in the payload; the column is the fallback.
    case 'gyver_stage': {
      const id = typeof p.import_job_id === 'string' ? p.import_job_id : n.import_job_id
      return id ? `/imports/${id}` : undefined
    }

    // The import story kinds link to the import they are about.
    case 'review_ready':
    case 'matches_ready':
    case 'conflicts_ready':
    case 'completed':
    case 'failed':
    case 'commit_failed':
    case 'duplicate_upload':
      return n.import_job_id ? `/imports/${n.import_job_id}` : undefined

    // One invoice: the payload's `invoice_id`, else the list.
    case 'invoice_sent':
    case 'invoice_send_failed':
      return typeof p.invoice_id === 'string' ? `/invoices/${p.invoice_id}` : '/invoices'

    // A billing run's outcome is on the invoices page.
    case 'billing_run_completed':
    case 'billing_run_failed':
      return '/invoices'

    // New clients: the rules they still need.
    case 'clients_created':
      return '/clients?rules_missing=true'

    default:
      return undefined
  }
}
