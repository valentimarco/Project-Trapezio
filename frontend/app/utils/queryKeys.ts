/**
 * Every query key of the app, in one place ("Frontend architecture":
 * every query has a key and the event dispatcher invalidates keys).
 *
 * Plain string arrays — Pinia Colada keys are JSON values and an event
 * action carries the same array it wants invalidated. A list key is a
 * prefix of its detail keys, so invalidating `qk.imports.all` also
 * refreshes every open import (`['imports', id]`, …) with it.
 */
export const qk = {
  imports: {
    /** `GET /imports` — the list, and the prefix of every import query. */
    all: ['imports'],
    /** `GET /imports/{id}` — the flow header, counters and report. */
    one: (id: string) => ['imports', id],
    /** `GET /imports/{id}/plan` (paginated by sheet). */
    plan: (id: string) => ['imports', id, 'plan'],
    /** `GET /imports/{id}/matches`. */
    matches: (id: string) => ['imports', id, 'matches'],
    /** `GET /imports/{id}/rows`. */
    rows: (id: string) => ['imports', id, 'rows'],
    /** `GET /imports/{id}/conflicts`. */
    conflicts: (id: string) => ['imports', id, 'conflicts'],
  },
  /** `GET /dashboard`. */
  dashboard: ['dashboard'],
  /** `GET /notifications` — the inbox, and the prefix of every notification query. */
  notifications: ['notifications'],
  /** `GET /notifications?unread=true&limit=1` — the bell's unread count (`total`). */
  notificationsUnread: ['notifications', 'unread'],
  clients: {
    /** `GET /clients` — the list, and the prefix of the client queries. */
    all: ['clients'],
    /** `GET /clients/{id}`. */
    one: (id: string) => ['clients', id],
    /** `GET/PUT /clients/{id}/rules`. */
    rules: (id: string) => ['clients', id, 'rules'],
  },
  /** `GET /candidates`. */
  candidates: { all: ['candidates'] },
  /** `GET /placements`. */
  placements: { all: ['placements'] },
  invoices: {
    /** `GET /invoices` — the list, and the prefix of the invoice queries. */
    all: ['invoices'],
    /** Any invoices list page (`['invoices', 'list', …]`). */
    list: ['invoices', 'list'],
    /** Home's invoice sources (`['invoices', 'home', …]`). */
    home: ['invoices', 'home'],
    /** The unfiltered invoice count (`?limit=1`, `total`). */
    total: ['invoices', 'total'],
    /** `GET/PATCH /invoices/{id}` — the editor. */
    one: (id: string) => ['invoices', id],
  },
  /** `GET /reports/...` — the read-only reports, under one prefix. */
  reports: {
    /** Invalidate to refresh every report. */
    all: ['reports'],
    /** `GET /reports/subscriptions-due`. */
    subscriptionsDue: ['reports', 'subscriptions-due'],
    /** `GET /reports/chase-list`. */
    chase: ['reports', 'chase-list'],
  },
  /**
   * The relationship explorer's lookups, all under `['relationships']`:
   * each mode and selection has its own prefix so switching reloads.
   */
  relationships: {
    /** Invalidate to reload the explorer's selection. */
    all: ['relationships'],
    /** The client mode lookups (`['relationships', 'client', id, …]`). */
    client: (id: string) => ['relationships', 'client', id],
    /** The candidate mode lookups (`['relationships', 'candidate', id, …]`). */
    candidate: (id: string) => ['relationships', 'candidate', id],
  },
  /** `GET /billing-runs`. */
  runs: { all: ['billing-runs'] },
  templates: {
    /** `GET /invoice-templates` — the list, and the prefix of every template query (incl. `['invoice-templates', 'options']`). */
    all: ['invoice-templates'],
    /** `GET/PUT /invoice-templates/{id}`. */
    one: (id: string) => ['invoice-templates', id],
    /** `GET /invoice-templates/catalog`. */
    catalog: ['invoice-templates', 'catalog'],
  },
  /** `GET/PUT /settings`. */
  settings: ['settings'],
}
