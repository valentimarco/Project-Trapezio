import { HttpResponse, http } from 'msw'
import type { HttpHandler } from 'msw'
import { mockEmit, mockUuid7, changedEvent } from '../bridge'
import { advance, saveDb } from '../db'
import type { MockDeps } from '../db'
import { fixtureRuleTypes } from '../fixtures/ruleTypes'
import type { Rule, RuleSet, RuleSetInput, RuleType } from '~/types'
import { corsHeaders, errorJson, preflight } from './passthrough'

/**
 * The rules fakes. `GET` serves `db.rules[id]` — the single source of
 * truth for `rules_configured`/`template_id` — or the unconfigured
 * default. `PUT` validates per the contract (courtesy emails,
 * external-id key pattern, `max_per_client`), assigns stable ids to
 * new blocks, stores the set (marking the client configured, also with
 * an empty list), swaps every `afterRules` snapshot of that client's
 * scenarios, and emits `changed` for clients and invoices.
 */

function nowIso(): string {
  return new Date().toISOString()
}

/** The unconfigured default a client without a rules entry gets. */
function unconfigured(clientId: string): RuleSet {
  return { client_id: clientId, configured: false, template_id: null, rules: [], updated_at: null }
}

const MAX_PER_CLIENT: Record<RuleType, number> = Object.fromEntries(fixtureRuleTypes.map(t => [t.type, t.max_per_client])) as Record<RuleType, number>

/** `PUT`'s validation; each failure is the contract's FieldError shape. */
function validateRules(rules: unknown): { ok: true; rules: Rule[] } | { ok: false; errors: { field: string; rule: string; message: string }[] } {
  if (!Array.isArray(rules)) {
    return { ok: false, errors: [{ field: 'rules', rule: 'required', message: 'rules must be a list of blocks' }] }
  }
  const errors: { field: string; rule: string; message: string }[] = []
  const seen: Partial<Record<RuleType, number>> = {}
  for (let i = 0; i < rules.length; i++) {
    const r = rules[i] as Record<string, unknown>
    const field = (name: string) => `rules[${i}].${name}`
    if (typeof r?.type !== 'string' || !(r.type in MAX_PER_CLIENT)) {
      errors.push({ field: `rules[${i}].type`, rule: 'unknown', message: 'Unknown rule block type' })
      continue
    }
    const type = r.type as RuleType
    seen[type] = (seen[type] ?? 0) + 1
    if (seen[type]! > MAX_PER_CLIENT[type]) {
      errors.push({ field: `rules[${i}].type`, rule: 'max_per_client', message: `At most ${MAX_PER_CLIENT[type]} ${type} block${MAX_PER_CLIENT[type] === 1 ? '' : 's'} per client` })
    }
    switch (type) {
      case 'courtesy_copies':
        if (!Array.isArray(r.emails) || r.emails.length < 1 || !r.emails.every((e: unknown) => typeof e === 'string' && e.includes('@'))) {
          errors.push({ field: field('emails'), rule: 'min_items', message: 'At least one courtesy email is required' })
        }
        break
      case 'require_external_id':
        if (typeof r.key !== 'string' || !/^[a-z][a-z0-9_]{0,39}$/.test(r.key)) {
          errors.push({ field: field('key'), rule: 'pattern', message: 'The key must be lowercase letters, digits or underscores, starting with a letter' })
        }
        if (typeof r.label !== 'string' || r.label === '') {
          errors.push({ field: field('label'), rule: 'required', message: 'A label is required' })
        }
        break
      case 'payment_terms':
        if (r.days !== 28 && r.days !== 30 && r.days !== 31) {
          errors.push({ field: field('days'), rule: 'enum', message: 'days must be 28, 30 or 31' })
        }
        break
      case 'billing_date':
        if (r.anchor !== 'start_date' && r.anchor !== 'signed_at') {
          errors.push({ field: field('anchor'), rule: 'enum', message: 'anchor must be start_date or signed_at' })
        }
        if (typeof r.offset_days !== 'number' || !Number.isInteger(r.offset_days) || r.offset_days < -365 || r.offset_days > 365) {
          errors.push({ field: field('offset_days'), rule: 'range', message: 'offset_days must be an integer between -365 and 365' })
        }
        break
      case 'require_po':
        break
    }
  }
  if (errors.length > 0) return { ok: false, errors }
  return { ok: true, rules: rules as Rule[] }
}

export function createRulesHandlers(deps: MockDeps): HttpHandler[] {
  return [
    // The palette: the fixture, in its order.
    http.get('*/rule-types', ({ request }) => {
      return HttpResponse.json({ items: fixtureRuleTypes }, { headers: corsHeaders(request) })
    }),

    http.get('*/clients/:id/rules', ({ request, params }) => {
      const db = deps.db()
      const id = String(params.id ?? '')
      return HttpResponse.json(db.rules[id] ?? unconfigured(id), { headers: corsHeaders(request) })
    }),

    http.put('*/clients/:id/rules', async ({ request, params }) => {
      const db = deps.db()
      const id = String(params.id ?? '')
      const input = await request.json() as RuleSetInput & { template_id?: unknown }

      if (input?.template_id !== undefined && input.template_id !== null && (typeof input.template_id !== 'string' || !(input.template_id in db.templates))) {
        return errorJson(request, 422, 'invalid_reference', 'Unknown template', [{ field: 'template_id', rule: 'invalid_reference', message: 'No template with this id' }])
      }
      const validated = validateRules(input?.rules)
      if (!validated.ok) {
        return errorJson(request, 422, 'validation_failed', 'Invalid rule set', validated.errors)
      }

      // Ids are stable across saves: a block without one gets a fresh UUIDv7-shaped id.
      const rules = validated.rules.map(r => ({ ...r, id: typeof r.id === 'string' && r.id !== '' ? r.id : mockUuid7() })) as Rule[]
      db.rules[id] = {
        client_id: id,
        configured: true,
        template_id: input?.template_id === undefined ? null : (input.template_id as string | null),
        rules,
        updated_at: nowIso(),
      }
      saveDb(db)

      // Every open invoice of the client is re-evaluated: the scripted
      // `afterRules` snapshot (Acme's unblock), when one exists.
      const invoiceIds: string[] = []
      for (const [invoiceId, scenario] of Object.entries(db.scenarios)) {
        if (scenario.current.client_id === id && advance(db, invoiceId, 'afterRules')) invoiceIds.push(invoiceId)
      }
      if (invoiceIds.length > 0) saveDb(db)

      mockEmit(changedEvent('clients', [id]))
      if (invoiceIds.length > 0) mockEmit(changedEvent('invoices', invoiceIds))
      return HttpResponse.json(db.rules[id], { headers: corsHeaders(request) })
    }),

    // ------------------------------------------------------------ preflight
    http.options('*/rule-types', ({ request }) => preflight(request)),
    http.options('*/clients/:id/rules', ({ request }) => preflight(request)),
  ]
}
