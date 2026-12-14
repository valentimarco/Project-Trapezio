/**
 * Display formatting for the billing UI.
 *
 * Money and percent values arrive from the API as decimal **strings**
 * (`"35000.00"`) and stay strings end to end: everything below works by
 * splitting and slicing text, never by parsing a float. Only `formatBytes`
 * takes a number, because file sizes are plain integers.
 */

/** What an empty value renders as (empty cells, `null` fields). */
const DASH = '—'

interface ParsedDecimal {
  sign: string
  int: string
  dec: string
}

/** `"-1234567.89"` → `{ sign: "-", int: "1234567", dec: "89" }`; null when malformed. */
function parseDecimalString(v: string | null | undefined): ParsedDecimal | null {
  if (typeof v !== 'string') return null
  const m = v.trim().match(/^(-?)(\d+)(?:\.(\d+))?$/)
  if (!m) return null
  return { sign: m[1] ?? '', int: m[2] ?? '', dec: m[3] ?? '' }
}

/** Groups an integer string by three digits: `"1234567"` → `"1.234.567"`. */
function groupThousands(int: string): string {
  return int.replace(/\B(?=(\d{3})+(?!\d))/g, '.')
}

/** `"35000.00"` → `"€ 35.000,00"`; negative keeps the sign before the symbol (`"-€ 5,50"`). */
export function formatMoney(v: string | null | undefined): string {
  const p = parseDecimalString(v)
  if (!p) return DASH
  return `${p.sign}€ ${groupThousands(p.int)},${p.dec.padEnd(2, '0')}`
}

/** `"15.50"` → `"15,50%"`. */
export function formatPercent(v: string | null | undefined): string {
  const p = parseDecimalString(v)
  if (!p) return DASH
  return `${p.sign}${groupThousands(p.int)},${p.dec.padEnd(2, '0')}%`
}

/** API `"YYYY-MM-DD"` → `"DD/MM/YYYY"`. */
export function formatDate(v: string | null | undefined): string {
  if (typeof v !== 'string') return DASH
  const m = v.match(/^(\d{4})-(\d{2})-(\d{2})$/)
  return m ? `${m[3]}/${m[2]}/${m[1]}` : DASH
}

/** Formats an RFC 3339 timestamp for the Rome timezone the users live in. */
const romeDateTime = new Intl.DateTimeFormat('it-IT', {
  timeZone: 'Europe/Rome',
  day: '2-digit',
  month: '2-digit',
  year: 'numeric',
  hour: '2-digit',
  minute: '2-digit',
  hourCycle: 'h23',
})

/**
 * ISO `"2026-03-01T14:30:00Z"` → `"01/03/2026 15:30"`: the API sends UTC and
 * the UI shows it as wall-clock time in Europe/Rome (UTC+1 winter, UTC+2
 * summer; explicit offsets in the string are honoured). A timestamp, not a
 * billing value, so `Date`/`Intl` are fine here.
 */
export function formatDateTime(iso: string | null | undefined): string {
  if (typeof iso !== 'string') return DASH
  const date = new Date(iso)
  if (Number.isNaN(date.getTime())) return DASH
  const parts = romeDateTime.formatToParts(date)
  const get = (type: Intl.DateTimeFormatPartTypes): string =>
    parts.find(part => part.type === type)?.value ?? ''
  return `${get('day')}/${get('month')}/${get('year')} ${get('hour')}:${get('minute')}`
}

/** `1153433` → `"1.1 MB"`; one decimal for KB/MB/GB/TB, base 1024, plain bytes below 1024. */
export function formatBytes(n: number): string {
  if (n < 1024) return `${n} B`
  const units = ['KB', 'MB', 'GB', 'TB']
  let value = n
  let unit = -1
  do {
    value /= 1024
    unit++
  } while (value >= 1024 && unit < units.length - 1)
  return `${value.toFixed(1)} ${units[unit]}`
}

/** `"1 record"`, `"2 records"`; an optional irregular plural is accepted. */
export function plural(n: number, singular: string, pluralForm = `${singular}s`): string {
  return `${n} ${n === 1 ? singular : pluralForm}`
}

/**
 * Normalizes what a person typed into a money/percent field into the API's
 * decimal-string format: `"€ 35.000"` → `"35000.00"`, `" 15,5 "` → `"15.50"`.
 *
 * Rules (string operations only):
 * - `€` and whitespace are stripped; one leading `-` or `+` sign is kept;
 * - with both `.` and `,` the last one is the decimal separator and the
 *   others must be thousands groups of 3 digits;
 * - a single `,` is the decimal separator;
 * - a single `.` reads as thousands only when no `,` is present, the part
 *   after it is exactly 3 digits and the part before it is a 1-3 digit
 *   group not starting with 0 (`"35.000"` → 35000, `"35000.555"` and
 *   `"0.500"` → null);
 * - at most 2 decimals, padded to 2.
 *
 * Returns null for anything that is not a decimal number: letters, more
 * than one sign, several commas, bad grouping, more than 2 decimals.
 */
export function normalizeDecimalInput(s: string): string | null {
  let t = s.replace(/€/g, '').replace(/\s/g, '')
  if (t === '') return null

  let sign = ''
  if (t[0] === '-' || t[0] === '+') {
    if (t[0] === '-') sign = '-'
    t = t.slice(1)
  }
  if (t === '' || /[-+]/.test(t)) return null // a sign is only allowed at the front
  if (!/^[0-9.,]+$/.test(t)) return null // letters and any other character

  const lastDot = t.lastIndexOf('.')
  const lastComma = t.lastIndexOf(',')
  const dots = lastDot === -1 ? 0 : t.split('.').length - 1
  const commas = lastComma === -1 ? 0 : t.split(',').length - 1

  let intPart: string
  let decPart: string

  if (dots > 0 && commas > 0) {
    // Both separators: the last one is the decimal, the other marks thousands.
    const last = Math.max(lastDot, lastComma)
    const joined = parseThousands(t.slice(0, last), t.charAt(last) === '.' ? ',' : '.')
    if (joined === null) return null
    intPart = joined
    decPart = t.slice(last + 1)
  } else if (commas > 0) {
    // Comma alone: a decimal separator, and only one of them.
    if (commas > 1) return null
    intPart = t.slice(0, lastComma)
    decPart = t.slice(lastComma + 1)
  } else if (dots > 1) {
    // Several dots: all of them are thousands separators.
    const joined = parseThousands(t, '.')
    if (joined === null) return null
    intPart = joined
    decPart = ''
  } else if (dots === 1) {
    const before = t.slice(0, lastDot)
    const after = t.slice(lastDot + 1)
    // Thousands only for a group that cannot start with 0: "0.500" means 0.5
    // (and is then rejected for its three decimals), never 500.
    if (after.length === 3 && /^[1-9]\d{0,2}$/.test(before)) {
      intPart = before + after // "35.000" → 35000
      decPart = ''
    } else {
      intPart = before // the dot is a decimal separator
      decPart = after
    }
  } else {
    intPart = t
    decPart = ''
  }

  if (decPart.length > 2) return null
  if (intPart === '') intPart = '0' // a lone ",5" is "0.50"
  intPart = intPart.replace(/^0+(?=\d)/, '') // "0035" → "35", "000" → "0"
  return `${sign}${intPart}.${decPart.padEnd(2, '0')}`
}

/**
 * Joins thousands groups: the first group is 1-3 digits not starting with 0,
 * every other is exactly 3 (`"35.000"` → `"35000"`, `"1.234.5"` → null,
 * `"0.500"` → null). The separator must actually occur in `intPart`.
 */
function parseThousands(intPart: string, sep: string): string | null {
  const groups = intPart.split(sep)
  const first = groups[0]
  if (first === undefined || !/^[1-9]\d{0,2}$/.test(first)) return null
  for (let i = 1; i < groups.length; i++) {
    if (!/^\d{3}$/.test(groups[i] ?? '')) return null
  }
  return groups.join('')
}
