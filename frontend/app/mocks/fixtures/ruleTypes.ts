import type { RuleTypeInfo } from '~/types'

/**
 * The rule block catalogue `GET /rule-types` serves, in palette order,
 * `max_per_client` 1 for every type except `require_external_id` (3 —
 * a client can require several external ids). The order and limits are
 * literals the rules palette renders as-is.
 */
export const fixtureRuleTypes: RuleTypeInfo[] = [
  {
    type: 'courtesy_copies',
    label: 'Courtesy copies',
    description: 'Email addresses that receive a copy of every invoice sent to the agency.',
    phase: 'on_send',
    max_per_client: 1,
  },
  {
    type: 'require_external_id',
    label: 'Require external id',
    description: 'The invoice must carry an external reference id before it can be sent.',
    phase: 'before_ready',
    max_per_client: 3,
  },
  {
    type: 'payment_terms',
    label: 'Payment terms',
    description: 'Days after the issue date until the invoice is due.',
    phase: 'on_send',
    max_per_client: 1,
  },
  {
    type: 'billing_date',
    label: 'Billing date',
    description: 'Bills the fee a fixed number of days after a placement date.',
    phase: 'before_calculation',
    max_per_client: 1,
  },
  {
    type: 'require_po',
    label: 'Require PO number',
    description: 'The invoice must carry a purchase order number before it can be sent.',
    phase: 'before_ready',
    max_per_client: 1,
  },
]
