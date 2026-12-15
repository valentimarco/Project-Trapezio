import { normalizeDecimalInput } from '~/utils/format'

/**
 * The manual placement form's pure validation.
 *
 * A candidate may be assigned to the same client more than once, but each
 * placement needs a different role; the role is required and at most 200
 * characters. RAL is required and must be greater than 0; the fee
 * percentage is optional (the client's default) and, when given, must be
 * between 0 and 100. Money and percentages stay strings from the form to
 * the contract.
 */
export interface PlacementFormValues {
  client_id?: string | null
  candidate_id?: string | null
  account_manager_id?: string | null
  role?: string | null
  signed_at?: string | null
  start_date?: string | null
  end_date?: string | null
  ral?: string | null
  fee_percentage?: string | null
}

function isIsoDate(text: string): boolean {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(text)) return false
  const date = new Date(`${text}T00:00:00Z`)
  return !Number.isNaN(date.getTime()) && date.toISOString().slice(0, 10) === text
}

/** `"15.50"` → true (normalized decimal strings only); false for negatives and anything above 100. */
function percentInRange(normalized: string): boolean {
  if (normalized.startsWith('-')) return false
  const [int = '', dec = ''] = normalized.split('.')
  if (int.length < 3) return true
  if (int.length > 3) return false
  if (int < '100') return true
  return int === '100' && dec === '00'
}

/** A normalized decimal string is greater than zero when it has a non-zero digit and no minus sign. */
function isPositiveDecimal(normalized: string): boolean {
  return !normalized.startsWith('-') && /[1-9]/.test(normalized)
}

/** Field-keyed error messages for a manual placement form; an empty object means valid. */
export function validatePlacementForm(form: PlacementFormValues): Record<string, string> {
  const errors: Record<string, string> = {}

  if ((form.client_id ?? '').trim() === '') errors.client_id = 'Choose a client'
  if ((form.candidate_id ?? '').trim() === '') errors.candidate_id = 'Choose a candidate'
  if ((form.account_manager_id ?? '').trim() === '') {
    errors.account_manager_id = 'Choose an account manager'
  }

  const role = (form.role ?? '').trim()
  if (role === '') errors.role = 'A role is required'
  else if (role.length > 200) errors.role = 'At most 200 characters'

  const signedAt = (form.signed_at ?? '').trim()
  if (signedAt === '') errors.signed_at = 'Signed on is required'
  else if (!isIsoDate(signedAt)) errors.signed_at = 'Use YYYY-MM-DD'

  const startDate = (form.start_date ?? '').trim()
  const endDate = (form.end_date ?? '').trim()
  if (startDate !== '' && !isIsoDate(startDate)) errors.start_date = 'Use YYYY-MM-DD'
  if (endDate !== '' && !isIsoDate(endDate)) errors.end_date = 'Use YYYY-MM-DD'
  if (startDate !== '' && endDate !== ''
    && isIsoDate(startDate) && isIsoDate(endDate) && endDate < startDate) {
    errors.end_date = 'End date cannot be before the start date'
  }

  const ralRaw = (form.ral ?? '').trim()
  if (ralRaw === '') {
    errors.ral = 'A RAL is required'
  } else {
    const ral = normalizeDecimalInput(ralRaw)
    if (ral === null) errors.ral = 'Not a valid amount'
    else if (!isPositiveDecimal(ral)) errors.ral = 'RAL must be greater than 0'
  }

  const feeRaw = (form.fee_percentage ?? '').trim()
  if (feeRaw !== '') {
    const fee = normalizeDecimalInput(feeRaw)
    if (fee === null) errors.fee_percentage = 'Not a valid percentage'
    else if (!percentInRange(fee)) errors.fee_percentage = 'Must be between 0 and 100'
  }

  return errors
}
