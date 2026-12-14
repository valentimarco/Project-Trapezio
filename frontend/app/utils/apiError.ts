import type { ImportStatus, InUseDetail } from '~/types'

/**
 * What the UI needs to show an error, whatever the backend sent:
 * the JSON envelope `{ error: { code, message, details } }`, a plain
 * text body (tus) or no body at all (network failure).
 */
export interface UiError {
  /** Envelope `error.code`; `network` when the server could not be reached. */
  code: string
  message: string
  /** `validation_failed` with field details: field name → human message. */
  fields: Record<string, string>
  /** Gate failures (confirm/diff): one line per problem. */
  list: string[]
  /** `wrong_state`: the import's current status. */
  status?: ImportStatus
  /** `in_use` on delete: what still references the record. */
  inUse: InUseDetail[]
}

/** Thrown by `unwrap` for any response that did not produce data. */
export class ApiError extends Error {
  status: number
  ui: UiError

  constructor(status: number, ui: UiError) {
    super(ui.message)
    this.name = 'ApiError'
    this.status = status
    this.ui = ui
  }
}

interface ErrorEnvelope {
  code: string
  message: string
  details?: unknown
}

/** The backend envelope: `{ error: { code, message, details? } }`. */
function asEnvelope(body: unknown): ErrorEnvelope | null {
  if (typeof body !== 'object' || body === null) return null
  const { error } = body as { error?: unknown }
  if (typeof error !== 'object' || error === null) return null
  const { code, message, details } = error as { code?: unknown; message?: unknown; details?: unknown }
  if (typeof code !== 'string' || typeof message !== 'string') return null
  return { code, message, details }
}

/** Field validation detail: `{ field, rule, message }`. */
function isFieldError(item: unknown): item is { field: string; message: string } {
  return (
    typeof item === 'object' && item !== null
    && typeof (item as { field?: unknown }).field === 'string'
    && typeof (item as { message?: unknown }).message === 'string'
  )
}

/** `in_use` detail: `{ resource, count }`. */
function isInUseDetail(item: unknown): item is InUseDetail {
  return (
    typeof item === 'object' && item !== null
    && typeof (item as { resource?: unknown }).resource === 'string'
    && typeof (item as { count?: unknown }).count === 'number'
  )
}

/**
 * Maps any error response onto `UiError`.
 * `status` 0 means the fetch itself failed (offline, DNS, refused).
 */
export function toUiError(status: number, body: unknown): UiError {
  if (status === 0) {
    return { code: 'network', message: 'Cannot reach the server', fields: {}, list: [], inUse: [] }
  }

  const envelope = asEnvelope(body)
  if (envelope) {
    const ui: UiError = { code: envelope.code, message: envelope.message, fields: {}, list: [], inUse: [] }

    if (Array.isArray(envelope.details)) {
      // FieldError[] (objects with `field`), gate messages (strings),
      // InUseDetail[] (objects with `resource`) — told apart by element shape.
      for (const item of envelope.details) {
        if (typeof item === 'string') ui.list.push(item)
        else if (isFieldError(item)) ui.fields[item.field] = item.message
        else if (isInUseDetail(item)) ui.inUse.push({ resource: item.resource, count: item.count })
      }
    } else if (typeof envelope.details === 'object' && envelope.details !== null) {
      // `wrong_state`: `{ status: ImportStatus }`.
      const details = envelope.details as { status?: unknown }
      if (typeof details.status === 'string') {
        ui.status = details.status as ImportStatus
        if (envelope.code === 'wrong_state') {
          ui.message = `This import is now ${details.status.replaceAll('_', ' ')}`
        }
      }
    }
    return ui
  }

  // No envelope: tus and other plain-text responses carry the message raw.
  const text = typeof body === 'string' ? body.trim() : ''
  return {
    code: status >= 500 ? 'internal' : 'bad_request',
    message: text || `Request failed with status ${status}`,
    fields: {},
    list: [],
    inUse: [],
  }
}
