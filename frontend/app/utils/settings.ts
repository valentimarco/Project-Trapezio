import type { Settings, SettingsInput } from '~/types'
import { isValidEmail } from './matches'

/**
 * Settings' pure helpers (design, "Settings"): the local-authority form,
 * the strict `SettingsInput` body (exactly the five contract keys, trimmed
 * and with empty optional fields as `null`) and the client-side logo gate
 * (PNG/JPEG/SVG and at most 1 MB, checked before the file is read).
 */

export interface SettingsForm {
  agency_name: string
  agency_email: string
  agency_address: string
  agency_vat_number: string
  logo_data_url: string
}

export const LOGO_MAX_BYTES = 1_048_576
export const LOGO_MAX_DATA_URL_LENGTH = 1_500_000

const LOGO_TYPES: ReadonlySet<string> = new Set([
  'image/png',
  'image/jpeg',
  'image/svg+xml',
])

function formText(value: unknown): string {
  return typeof value === 'string' ? value.trim() : ''
}

/** The form seeded from a `GET/PUT /settings` response (nulls become empty fields). */
export function settingsForm(settings: Settings | null | undefined): SettingsForm {
  return {
    agency_name: typeof settings?.agency_name === 'string' ? settings.agency_name : '',
    agency_email: typeof settings?.agency_email === 'string' ? settings.agency_email : '',
    agency_address: typeof settings?.agency_address === 'string' ? settings.agency_address : '',
    agency_vat_number: typeof settings?.agency_vat_number === 'string' ? settings.agency_vat_number : '',
    logo_data_url: typeof settings?.logo_data_url === 'string' ? settings.logo_data_url : '',
  }
}

/**
 * Form → `PUT /settings` body. Returns `{ errors }` when invalid, else
 * `{ value }` with exactly `agency_name`, `agency_email`, `agency_address`,
 * `agency_vat_number` and `logo_data_url`.
 */
export function settingsInput(
  form: Partial<Record<keyof SettingsForm, string | null | undefined>>,
): { value?: SettingsInput; errors?: Record<string, string> } {
  const errors: Record<string, string> = {}

  const agencyName = formText(form.agency_name)
  if (agencyName === '') errors.agency_name = 'Required'
  else if (agencyName.length > 200) errors.agency_name = 'At most 200 characters'

  const agencyEmail = formText(form.agency_email)
  if (agencyEmail === '') errors.agency_email = 'Required'
  else if (agencyEmail.length > 254) errors.agency_email = 'At most 254 characters'
  else if (!isValidEmail(agencyEmail)) errors.agency_email = 'Enter a valid email'

  const agencyAddress = formText(form.agency_address)
  if (agencyAddress.length > 1000) errors.agency_address = 'At most 1000 characters'

  const agencyVatNumber = formText(form.agency_vat_number)
  if (agencyVatNumber.length > 50) errors.agency_vat_number = 'At most 50 characters'

  const logoDataUrl = formText(form.logo_data_url)
  if (logoDataUrl.length > LOGO_MAX_DATA_URL_LENGTH) errors.logo_data_url = 'The logo is too large'

  if (Object.keys(errors).length > 0) return { errors }

  return {
    value: {
      agency_name: agencyName,
      agency_email: agencyEmail,
      agency_address: agencyAddress === '' ? null : agencyAddress,
      agency_vat_number: agencyVatNumber === '' ? null : agencyVatNumber,
      logo_data_url: logoDataUrl === '' ? null : logoDataUrl,
    },
  }
}

/** Why a picked logo cannot be used, or null when it can (checked before reading). */
export function logoError(file: { size: number; type: string }): string | null {
  if (typeof file?.type !== 'string' || !LOGO_TYPES.has(file.type)) {
    return 'Use a PNG, JPEG or SVG image'
  }
  if (typeof file.size === 'number' && file.size > LOGO_MAX_BYTES) {
    return 'The logo must be 1 MB or smaller'
  }
  return null
}
