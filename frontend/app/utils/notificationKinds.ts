import type { Notification } from '~/types'
import { statusColor, type StatusColor } from './statusColor'

/**
 * The ONE notification-kind table: every kind's badge/toast colour and the
 * link builder used by both `routeEvent`'s toast and the inbox list. The
 * event router, the slideover and `notificationLink` all read this table —
 * no colour or link is duplicated elsewhere.
 */

type BillingSchemas = import('~/types/billing').components['schemas']

/** Notification kinds of both specs: openapi.yaml's eight plus the billing additions. */
export type NotificationKind = Notification['kind'] | BillingSchemas['NotificationKind']

/** A notification off the wire: `Notification`'s shape with the kinds of both specs. */
export type WireNotification = Omit<Notification, 'kind'> & { kind: NotificationKind }

export interface NotificationKindInfo {
  color: StatusColor
  link(n: WireNotification): string | undefined
}

function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === 'object' && v !== null
}

/** The notification's payload, whatever its kind, as a plain record. */
function payloadOf(n: WireNotification): Record<string, unknown> {
  return isRecord(n.payload) ? n.payload as Record<string, unknown> : {}
}

function importLink(id: string | null | undefined): string | undefined {
  return id ? `/imports/${id}` : undefined
}

const IMPORT_KINDS = [
  'review_ready',
  'matches_ready',
  'conflicts_ready',
  'completed',
  'failed',
  'commit_failed',
  'duplicate_upload',
] as const

const importEntry = (color: StatusColor): NotificationKindInfo => ({
  color,
  link: n => importLink(n.import_job_id),
})

export const NOTIFICATION_KINDS: Record<NotificationKind, NotificationKindInfo> = {
  review_ready: importEntry(statusColor('import', 'awaiting_review')),
  matches_ready: importEntry(statusColor('import', 'awaiting_matches')),
  conflicts_ready: importEntry(statusColor('import', 'awaiting_commit')),
  completed: importEntry(statusColor('import', 'completed')),
  failed: importEntry(statusColor('import', 'failed')),
  commit_failed: importEntry('error'),
  duplicate_upload: importEntry('warning'),
  gyver_stage: {
    color: 'neutral',
    link: (n) => {
      const p = payloadOf(n)
      const id = typeof p.import_job_id === 'string' ? p.import_job_id : n.import_job_id
      return importLink(id)
    },
  },
  clients_created: {
    color: 'info',
    link: () => '/clients?rules_missing=true',
  },
  billing_run_completed: {
    color: 'success',
    link: () => '/invoices',
  },
  billing_run_failed: {
    color: 'error',
    link: () => '/invoices',
  },
  invoice_sent: {
    color: 'success',
    link: (n) => {
      const p = payloadOf(n)
      return typeof p.invoice_id === 'string' ? `/invoices/${p.invoice_id}` : '/invoices'
    },
  },
  invoice_send_failed: {
    color: 'error',
    link: (n) => {
      const p = payloadOf(n)
      return typeof p.invoice_id === 'string' ? `/invoices/${p.invoice_id}` : '/invoices'
    },
  },
}

/** The badge/toast colour for a kind (unknown kinds are neutral). */
export function notificationColor(kind: NotificationKind): StatusColor {
  return NOTIFICATION_KINDS[kind]?.color ?? 'neutral'
}

/** Where a notification points in the app (unknown kinds have no target). */
export function notificationLinkFor(n: WireNotification): string | undefined {
  return NOTIFICATION_KINDS[n.kind]?.link(n)
}

export { IMPORT_KINDS }
