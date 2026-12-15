import type { NavigationMenuItem } from '@nuxt/ui'
import type { Dashboard } from '~/types'

/**
 * The sidebar's links ("Information architecture"), with the dashboard's
 * needs-you counts as badges: Imports = imports waiting for the user,
 * Invoices = blocked + ready_for_review + send_failed (a count of invoices
 * to work through, never a money value), Clients = clients without rules.
 * A badge only appears when there is something to do, so a dashboard that
 * is still loading (or failing until the billing API exists) shows none.
 * Reports carries no badge: it is a set of read-only reports and the
 * relationship explorer, and sits last in the list.
 */
export function navItems(d: Dashboard | undefined): NavigationMenuItem[] {
  const invoicesToReview = d ? d.invoices.blocked + d.invoices.ready_for_review + d.invoices.send_failed : 0
  const badge = (count: number) => (count > 0 ? String(count) : undefined)

  return [
    {
      label: 'Home',
      icon: 'i-lucide-house',
      to: '/',
    },
    {
      label: 'Imports',
      icon: 'i-lucide-file-up',
      to: '/imports',
      badge: badge(d?.imports_needs_action ?? 0),
    },
    {
      label: 'Invoices',
      icon: 'i-lucide-receipt',
      to: '/invoices',
      badge: badge(invoicesToReview),
    },
    {
      label: 'Clients',
      icon: 'i-lucide-building-2',
      to: '/clients',
      badge: badge(d?.clients_rules_missing ?? 0),
    },
    {
      label: 'Candidates',
      icon: 'i-lucide-users',
      to: '/candidates',
    },
    {
      label: 'Templates',
      icon: 'i-lucide-file-text',
      to: '/templates',
    },
    {
      label: 'Settings',
      icon: 'i-lucide-settings',
      to: '/settings',
    },
    {
      label: 'Reports',
      icon: 'i-lucide-chart-column',
      to: '/reports',
    },
  ]
}
