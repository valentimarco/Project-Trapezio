import { describe, expect, it } from 'vitest'
import { navItems } from '../../app/utils/navItems'
import type { Dashboard } from '../../app/types'

describe('navItems', () => {
  it('nav badges from dashboard', () => {
    const items = navItems({ imports_needs_action: 2, imports_running: 1, clients_rules_missing: 3,
      invoices: { blocked: 12, ready_for_review: 4, issued_unpaid: 8, overdue: 2, send_failed: 1, unpaid_total: '0.00', overdue_total: '0.00' }, last_billing_run: null } as Dashboard)
    expect(items.map(i => i.label)).toEqual(['Home', 'Imports', 'Invoices', 'Clients', 'Candidates', 'Templates', 'Reports', 'Settings'])
    expect(items.map(i => i.to)).toEqual(['/', '/imports', '/invoices', '/clients', '/candidates', '/templates', '/reports', '/settings'])
    expect(items[1].badge).toBe('2'); expect(items[2].badge).toBe('17'); expect(items[3].badge).toBe('3'); expect(items[0].badge).toBeUndefined()
  })

  it('icons', () => {
    expect(navItems(undefined).map(i => i.icon)).toEqual([
      'i-lucide-house', 'i-lucide-file-up', 'i-lucide-receipt', 'i-lucide-building-2',
      'i-lucide-users', 'i-lucide-file-text', 'i-lucide-chart-column', 'i-lucide-settings',
    ])
  })

  it('no badges when nothing needs the user', () => {
    const zero = navItems({ imports_needs_action: 0, imports_running: 3, clients_rules_missing: 0,
      invoices: { blocked: 0, ready_for_review: 0, issued_unpaid: 5, overdue: 1, send_failed: 0, unpaid_total: '0.00', overdue_total: '0.00' }, last_billing_run: null } as Dashboard)
    expect(zero.map(i => i.badge)).toEqual([undefined, undefined, undefined, undefined, undefined, undefined, undefined, undefined])
  })

  it('no badges without a dashboard', () => {
    // Until the billing API exists the dashboard query errors: the sidebar
    // still renders, without any badge.
    expect(navItems(undefined).map(i => i.badge)).toEqual([undefined, undefined, undefined, undefined, undefined, undefined, undefined, undefined])
  })

  it('running imports are not a badge', () => {
    const items = navItems({ imports_needs_action: 0, imports_running: 7, clients_rules_missing: 0,
      invoices: { blocked: 0, ready_for_review: 0, issued_unpaid: 0, overdue: 0, send_failed: 0, unpaid_total: '0.00', overdue_total: '0.00' }, last_billing_run: null } as Dashboard)
    expect(items[1].badge).toBeUndefined()
  })
})
