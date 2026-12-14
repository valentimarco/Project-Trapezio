import type { Rule, RuleSetInput, RuleType, RuleTypeInfo } from '~/types'
import { isValidEmail } from './email'

/**
 * The client rule builder's pure model helpers: block defaults, palette
 * limits, immutable reordering, the read-back sentence (`describeRules`),
 * the server's `FieldError[]` mapped onto blocks, the strict `PUT` body,
 * the client-side pre-check (the server stays authoritative) and the dirty
 * comparison that decides whether Save is available.
 *
 * The frontend never evaluates a rule: `describeRules` only reads the draft
 * back as a sentence.
 */

const KEY_PATTERN = /^[a-z][a-z0-9_]{0,39}$/

const TYPE_LABELS: Record<RuleType, string> = {
  courtesy_copies: 'Courtesy copies',
  require_external_id: 'Require external id',
  payment_terms: 'Payment terms',
  billing_date: 'Billing date',
  require_po: 'Require PO',
}

/** A new block of `type`, with the contract's defaults and no id. */
export function newRule(type: RuleType): Rule {
  switch (type) {
    case 'courtesy_copies':
      return { type, emails: [] }
    case 'require_external_id':
      return { type, key: 'crm_id', label: 'CRM id' }
    case 'payment_terms':
      return { type, days: 30 }
    case 'billing_date':
      return { type, anchor: 'start_date', offset_days: 0 }
    case 'require_po':
      return { type }
  }
}

/** The readable block title from the type alone (fallback when the catalogue is unavailable). */
export function typeLabel(type: RuleType): string {
  return TYPE_LABELS[type] ?? type
}

/** Whether the palette may add another block of `type` (unknown type → never). */
export function canAdd(type: RuleType, rules: Rule[], types: RuleTypeInfo[]): boolean {
  const info = types.find(item => item.type === type)
  if (!info) return false
  const count = rules.filter(rule => rule.type === type).length
  return count < info.max_per_client
}

/**
 * Moves the block at `from` to `to`, clamping both indices to the list.
 * Immutable; `from === to` (or an empty list) returns the same array.
 */
export function moveRule(rules: Rule[], from: number, to: number): Rule[] {
  if (rules.length === 0) return rules
  const clamp = (index: number): number => Math.max(0, Math.min(rules.length - 1, index))
  const source = clamp(from)
  const target = clamp(to)
  if (source === target) return rules
  const next = [...rules]
  const [item] = next.splice(source, 1)
  next.splice(target, 0, item!)
  return next
}

function anchorLabel(anchor: 'start_date' | 'signed_at'): string {
  return anchor === 'signed_at' ? 'signing date' : 'start date'
}

function offsetText(offsetDays: number): string {
  if (offsetDays === 0) return ''
  if (offsetDays > 0) return ` + ${offsetDays} days`
  return ` \u2212 ${Math.abs(offsetDays)} days`
}

/**
 * The plain sentence under the blocks, read from the draft only:
 * gating blocks in list order, then payment terms, then courtesy copies.
 */
export function describeRules(clientName: string, rules: Rule[]): string {
  const parts: string[] = []
  let paymentTerms: number | null = null
  let courtesyCount: number | null = null

  for (const rule of rules) {
    switch (rule.type) {
      case 'billing_date':
        parts.push(`the billing date (${anchorLabel(rule.anchor)}${offsetText(rule.offset_days)}) is reached`)
        break
      case 'require_external_id':
        parts.push(`the ${rule.label} is filled`)
        break
      case 'require_po':
        parts.push('a PO number is set')
        break
      case 'payment_terms':
        if (paymentTerms === null) paymentTerms = rule.days
        break
      case 'courtesy_copies':
        if (courtesyCount === null) courtesyCount = rule.emails.length
        break
    }
  }

  let sentence = parts.length === 0
    ? `An invoice for ${clientName} becomes Ready as soon as its data is complete.`
    : `An invoice for ${clientName} becomes Ready when ${parts.join(' and ')}.`

  if (paymentTerms !== null) sentence += ` Due ${paymentTerms} days after issue.`
  if (courtesyCount !== null) sentence += ` Copies to ${courtesyCount} address${courtesyCount === 1 ? '' : 'es'}.`
  return sentence
}

/**
 * Maps the API's `FieldError` map onto blocks: `rules[2].emails` →
 * `{2: {emails: msg}}`, `rules[2]` → `{2: {_: msg}}`, top-level fields
 * (`template_id`, `rules`) → index `-1` with key `_`.
 */
export function ruleFieldErrors(fields: Record<string, string>): Record<number, Record<string, string>> {
  const result: Record<number, Record<string, string>> = {}
  const put = (index: number, key: string, message: string): void => {
    const block = (result[index] ??= {})
    block[key] = message
  }

  for (const [field, message] of Object.entries(fields)) {
    const match = /^rules\[(\d+)\](?:\.(.+))?$/.exec(field)
    if (match) {
      const index = Number(match[1])
      put(index, match[2] ?? '_', message)
    } else {
      put(-1, '_', message)
    }
  }
  return result
}

/**
 * Splits the tags input's value into the typed list (kept in the input,
 * invalid entries included) and the valid addresses that go into the model,
 * with the inline error while anything is rejected.
 */
export function courtesyEmails(incoming: unknown): { input: string[]; valid: string[]; error: string } {
  const list = Array.isArray(incoming) ? incoming.map(item => String(item).trim()) : []
  const valid: string[] = []
  let invalid = false
  for (const email of list) {
    if (email !== '' && isValidEmail(email)) valid.push(email)
    else invalid = true
  }
  return { input: list, valid, error: invalid ? 'Enter a valid email' : '' }
}

/** The strict `PUT /clients/{id}/rules` body: only schema keys, ids only when present, emails cloned. */
export function rulesToInput(rules: Rule[], templateId: string | null): RuleSetInput {
  const clean = rules.map((rule): Rule => {
    const id = typeof rule.id === 'string' && rule.id !== '' ? { id: rule.id } : {}
    switch (rule.type) {
      case 'courtesy_copies':
        return { ...id, type: 'courtesy_copies', emails: [...rule.emails] }
      case 'require_external_id':
        return { ...id, type: 'require_external_id', key: rule.key, label: rule.label }
      case 'payment_terms':
        return { ...id, type: 'payment_terms', days: rule.days }
      case 'billing_date':
        return { ...id, type: 'billing_date', anchor: rule.anchor, offset_days: rule.offset_days }
      case 'require_po':
        return { ...id, type: 'require_po' }
    }
  })
  return { template_id: templateId, rules: clean }
}

/**
 * Client-side pre-check mirroring the contract, keyed by block index
 * (`{2: {emails: '…'}}`). The server's 422 stays authoritative.
 */
export function validateRules(rules: Rule[]): Record<number, Record<string, string>> {
  const errors: Record<number, Record<string, string>> = {}

  rules.forEach((rule, index) => {
    const fail = (key: string, message: string): void => {
      const block = (errors[index] ??= {})
      block[key] = message
    }

    switch (rule.type) {
      case 'courtesy_copies': {
        if (!Array.isArray(rule.emails) || rule.emails.length === 0) {
          fail('emails', 'At least one email is required')
        } else if (!rule.emails.every(email => typeof email === 'string' && isValidEmail(email.trim()))) {
          fail('emails', 'Enter a valid email')
        }
        break
      }
      case 'require_external_id': {
        if (typeof rule.key !== 'string' || !KEY_PATTERN.test(rule.key)) {
          fail('key', 'Use lowercase letters, digits or underscores, starting with a letter')
        }
        const label = typeof rule.label === 'string' ? rule.label.trim() : ''
        if (label === '') fail('label', 'Required')
        else if (rule.label.length > 100) fail('label', 'At most 100 characters')
        break
      }
      case 'payment_terms': {
        if (rule.days !== 28 && rule.days !== 30 && rule.days !== 31) {
          fail('days', 'Choose 28, 30 or 31 days')
        }
        break
      }
      case 'billing_date': {
        if (rule.anchor !== 'start_date' && rule.anchor !== 'signed_at') {
          fail('anchor', 'Choose a placement date')
        }
        if (typeof rule.offset_days !== 'number' || !Number.isInteger(rule.offset_days) || rule.offset_days < -365 || rule.offset_days > 365) {
          fail('offset_days', 'Use a whole number between -365 and 365')
        }
        break
      }
      case 'require_po':
        break
    }
  })

  return errors
}

function deepEqual(a: unknown, b: unknown): boolean {
  if (a === b) return true
  if (typeof a !== typeof b) return false
  if (Array.isArray(a) || Array.isArray(b)) {
    if (!Array.isArray(a) || !Array.isArray(b) || a.length !== b.length) return false
    return a.every((value, index) => deepEqual(value, b[index]))
  }
  if (typeof a === 'object' && a !== null && typeof b === 'object' && b !== null) {
    const aKeys = Object.keys(a)
    const bKeys = Object.keys(b)
    if (aKeys.length !== bKeys.length) return false
    return aKeys.every(key =>
      Object.prototype.hasOwnProperty.call(b, key)
      && deepEqual((a as Record<string, unknown>)[key], (b as Record<string, unknown>)[key]),
    )
  }
  return false
}

/** Whether the draft differs from the baseline, ignoring key order. */
export function isDirty(a: Rule[], aTemplate: string | null, b: Rule[], bTemplate: string | null): boolean {
  return aTemplate !== bTemplate || !deepEqual(a, b)
}

/**
 * The single Save predicate: the button's disabled state and Enter/form
 * submission both use it, so the two paths can never disagree.
 */
export function canSaveRules(state: {
  saving: boolean
  dirty: boolean
  configured: boolean
  errors: Record<number, Record<string, string>>
}): boolean {
  return !state.saving
    && Object.keys(state.errors).length === 0
    && (state.dirty || !state.configured)
}
