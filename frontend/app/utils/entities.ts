import { CalendarDate, type DateValue } from '@internationalized/date'
import type { Client } from '~/types'

/**
 * The write bodies of the entity pages. A `PUT` replaces every editable
 * field, so each helper returns exactly the contract's keys — never the
 * decorated read shape (`rules_configured`, ids, timestamps …) the API
 * would reject as unknown.
 */

/** `YYYY-MM-DD` and a real calendar day (no rolling `02-30` into March). */
function isIsoDate(text: string): boolean {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(text)) return false
  const date = new Date(`${text}T00:00:00Z`)
  return !Number.isNaN(date.getTime()) && date.toISOString().slice(0, 10) === text
}

function pad(n: number): string {
  return String(n).padStart(2, '0')
}

/** A UInputDate value → the API's `YYYY-MM-DD`; null when missing or impossible. */
export function toIsoDate(value: DateValue | null | undefined): string | null {
  if (!value) return null
  const iso = `${String(value.year).padStart(4, '0')}-${pad(value.month)}-${pad(value.day)}`
  return isIsoDate(iso) ? iso : null
}

/** The API's `YYYY-MM-DD` → a UInputDate value; null when missing or impossible. */
export function fromIsoDate(value: string | null | undefined): CalendarDate | null {
  if (typeof value !== 'string' || !isIsoDate(value)) return null
  const [year, month, day] = value.split('-').map(Number)
  return new CalendarDate(year!, month!, day!)
}

export interface ClientForm {
  name: string
  fee_percentage: string
}

/**
 * `PUT /clients/{id}`'s body: the edited name and fee, plus the client's
 * `billing_config` exactly as the GET returned it (the frontend does not
 * edit it, but the PUT replaces it).
 */
export function clientPutBody(client: Pick<Client, 'billing_config'>, form: ClientForm): {
  name: string
  fee_percentage: string
  billing_config: Client['billing_config']
} {
  return {
    name: form.name.trim(),
    fee_percentage: form.fee_percentage,
    billing_config: client.billing_config,
  }
}

export interface CandidateForm {
  first_name: string
  last_name: string
  birth_date: DateValue | string | null
  nationality: string | null
  main_role: string | null
}

function nullableText(value: string | null | undefined): string | null {
  if (typeof value !== 'string') return null
  const trimmed = value.trim()
  return trimmed === '' ? null : trimmed
}

/**
 * `PUT /candidates/{id}`'s body. Names stay strings (they are required),
 * every optional text becomes `null` when blank, and the date is the
 * calendar day the picker shows — no timezone round-tripping.
 */
export function candidateInput(form: CandidateForm): {
  first_name: string
  last_name: string
  birth_date: string | null
  nationality: string | null
  main_role: string | null
} {
  return {
    first_name: form.first_name.trim(),
    last_name: form.last_name.trim(),
    birth_date: typeof form.birth_date === 'string'
      ? (isIsoDate(form.birth_date) ? form.birth_date : null)
      : toIsoDate(form.birth_date),
    nationality: nullableText(form.nationality),
    main_role: nullableText(form.main_role),
  }
}

/** What a client's rules badge says: the real backend sends nothing yet, hence `unknown`. */
export type RulesState = 'configured' | 'missing' | 'unknown'

/** `true` → configured, `false` → missing, absent → unknown (not "missing": it is not known). */
export function rulesState(client: Pick<Client, 'rules_configured'>): RulesState {
  const value = client.rules_configured as boolean | undefined
  if (value === true) return 'configured'
  if (value === false) return 'missing'
  return 'unknown'
}
