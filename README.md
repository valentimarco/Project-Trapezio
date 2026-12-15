# Gyver

Gyver is an import-first invoicing back office for a recruiting agency. The
agency places engineers (**candidates**) at companies (**clients**) and earns
money from a success fee per placement (the candidate's yearly gross salary,
**RAL**, times the client's fee percentage) and from monthly subscriptions.
Today the team tracks all of this in Excel, in files with Italian or English
headers, extra columns, several sheets, title rows and mixed number/date
formats.

Gyver:

1. **Imports** those workbooks into clean clients, candidates, account
   managers, placements and subscriptions — reliably even for 1M rows, never
   silently overwriting or duplicating data.
2. **Calculates invoices** with a background billing run, using per-client
   rules and invoice templates.
3. Lets a person **review, complete, issue and track** each invoice.

It is a school project with fake data, designed as if it were real: it scales
horizontally through workers and Postgres jobs, and all money is handled as
decimals/strings, never `float64`.

## The idea

Everything follows two rules:

- **A person decides, the machine proposes.** An LLM proposes how an unknown
  sheet maps to fields; fuzzy matching proposes which existing client or
  candidate a name refers to. Nothing becomes data until a person has seen it.
- **The frontend only displays and submits.** Fee amounts, totals, due dates,
  rule results, missing items and invoice statuses are calculated on the
  backend.

The import pipeline handles the three hard parts of messy spreadsheets:
large files, a slow/unreliable LLM, and human judgement.

- The LLM runs **once per unknown sheet layout**, not per row; its answer is
  only a plan of column targets and parsers.
- All value parsing and validation is deterministic Go code, shared with the
  review screen's live preview.
- A confirmed layout is remembered by header signature, so the next file with
  the same headers skips the LLM and plan review.
- Each human review is a persisted state, not an open request: the user can
  close the tab and come back later.
- The file is streamed, split into 5,000-row CSV chunks and processed in
  parallel; the commit is a series of small idempotent batches keyed on
  natural keys, with snapshots catching edits made since the diff.

## Running the project

Requirements: Docker with Docker Compose. **All Go, Bun, test and dev commands
run inside containers**, not on the host.

```bash
cp .env.example .env
# Edit .env: set LLM_MODEL (and LLM_BASE_URL / LLM_API_KEY for your provider)
docker compose up -d --build
```

The compose stack starts:

| Service | Where | Notes |
| --- | --- | --- |
| `frontend` | http://localhost:3000 | Nuxt dev server with hot reload, mounted from `./frontend` |
| `api` | http://localhost:8080 | Go API; health at `/healthz` |
| `worker` | — | River workers (scale with `docker compose up -d --scale worker=3 worker`) |
| `postgres` | localhost:5432 | Postgres 18, published for backend tests |
| `migrate` | — | One-shot migration service |
| `ollama` | localhost:11434 | LLM endpoint in the default dev stack |

The default compose file reserves an NVIDIA GPU for `ollama`. If you use a
different OpenAI-compatible endpoint or no model, adjust `LLM_BASE_URL`,
`LLM_API_KEY`, `LLM_MODEL` and the `ollama` service as needed. Profiling with
an unreachable LLM still works: it falls back to an empty plan you can edit in
the review screen.

### LLM provider

Gyver only needs an OpenAI-compatible `POST {LLM_BASE_URL}/chat/completions`
endpoint. Set `LLM_BASE_URL`, `LLM_API_KEY` and `LLM_MODEL` in `.env`:

- **Ollama (default)** — `LLM_BASE_URL=http://ollama:11434/v1`,
  `LLM_API_KEY=ollama`, `LLM_MODEL` set to the pulled model. The default
  compose file reserves an NVIDIA GPU for the `ollama` service. On a machine
  without an NVIDIA GPU, Ollama still works on CPU (slow) or on the host, but
  a hosted endpoint may be preferable.
- **Any OpenAI-compatible API** — vLLM, LM Studio, llama.cpp server, OpenAI,
  Groq, Together, OpenRouter, etc. Point `LLM_BASE_URL` at the API base
  including `/v1` (the client appends `/chat/completions`). If you don't use
  the bundled Ollama, remove the `ollama` service from `compose.yaml` and the
  `api.depends_on.ollama` entry; otherwise compose will still try to start
  Ollama with the GPU reservation.
- **OpenRouter free models (no NVIDIA GPU needed)** — OpenRouter offers
  several `:free` models, which is a good way to run Gyver without a local
  GPU. Create an API key at openrouter.ai and set:

  ```dotenv
  LLM_BASE_URL=https://openrouter.ai/api/v1
  LLM_API_KEY=sk-or-v1-your-key-here
  LLM_MODEL=vendor/model:free
  LLM_REQUIRE_PARAMETERS=true
  ```

  Pick a current model id from <https://openrouter.ai/models> (filter for
  free models; ids end in `:free`). `LLM_REQUIRE_PARAMETERS=true` makes
  OpenRouter only route to providers that support the strict JSON-schema
  parameters Gyver sends. Free models are rate-limited and some truncate or
  fail to produce valid plan JSON; if profiling returns no usable plan, try a
  stronger model or local Ollama. Profiling with an unreachable or failing
  LLM still works: it falls back to an empty plan you can edit in the review
  screen.

`frontend/Dockerfile` is the production SPA image (built with `bun run build`,
serving `.output`); compose uses `frontend/Dockerfile.dev` instead.

### Configuration

`.env.example` has the full list with defaults. Main settings:

- `DATABASE_URL`, `POSTGRES_*` — Postgres connection.
- `LLM_BASE_URL`, `LLM_API_KEY`, `LLM_MODEL`, optional `LLM_TEMPERATURE`,
  `LLM_REQUIRE_PARAMETERS` — OpenAI-compatible endpoint for sheet profiling.
- `POSTHOG_API_KEY`, `POSTHOG_HOST`, `POSTHOG_LLM_CAPTURE_CONTENT` — optional
  PostHog analytics and LLM tracing; empty key disables it completely.
- `CORS_ORIGINS`, `UPLOAD_MAX_BYTES`, `DATA_DIR`, `LOG_LEVEL`, `CHUNK_ROWS`,
  `COMMIT_BATCH`, `CHUNK_WORKERS`, `DB_MAX_CONNS`,
  `BILLING_RUN_AFTER_IMPORT` — server and pipeline tuning.
- Frontend (compose): `NUXT_PUBLIC_API_URL`, `NUXT_PUBLIC_POSTHOG_KEY`,
  `NUXT_PUBLIC_POSTHOG_HOST`.

### Tests

Backend integration tests use the compose Postgres on localhost:5432:

```bash
docker compose up -d postgres
docker run --rm --network host -v "$PWD":/src -w /src \
  -v gyver-gomod:/go/pkg/mod -e GOFLAGS=-buildvcs=false \
  golang:1.27 go test ./... -count=1
```

Set `TEST_DATABASE_URL` to point at another test database (default uses
`gyver:gyver@localhost:5432/gyver`). Each package prepares a migrated template
database and clones a per-test database from it.

Frontend unit tests and typecheck:

```bash
docker run --rm --user "$(id -u):$(id -g)" -e HOME=/tmp \
  -v "$PWD":/repo -w /repo/frontend oven/bun:1 bun run test

docker run --rm --user "$(id -u):$(id -g)" -e HOME=/tmp \
  -v "$PWD":/repo -w /repo/frontend oven/bun:1 bun run typecheck
```

The Playwright import smoke test runs against an isolated compose stack; the
exact setup, ports and teardown are in
[`frontend/README.md`](frontend/README.md#end-to-end-smoke).

### Fixtures

`testdata/fixtures/` contains deterministic generated workbooks and expected
results:

- `best.xlsx` — clean references (40 clients, 478 candidates, 6 account
  managers, 531 placements, 40 subscriptions).
- `typical.xlsx` — title rows, mixed Italian date/money formats, missing
  values, name variants.
- `worst.xlsx` — wide sparse sheets, ambiguous names, invalid rows, duplicate
  placements across sheets, notes sheet.

Regenerate with `go run ./cmd/genfixtures -out testdata/fixtures [-seed 42]
[-large]` inside Docker; `-large` writes the gitignored 1M-row workbook.

## How it works

### Import pipeline

Every import moves through a durable state machine:

`uploaded → profiling → awaiting_review → splitting → processing → resolving → awaiting_matches → diffing → awaiting_commit → commit_queued → committing → completed`

plus `failed` and `cancelled`. A state change, its next River job and its
notification are written in one Postgres transaction.

```mermaid
flowchart LR
  U[Resumable upload · tus] --> P[Profile]
  P -->|awaiting_review| R1{Review 1: plan}
  R1 -->|confirm| S[Split into CSV chunks]
  S --> C1[Chunk 1] & C2[Chunk 2] & Cn[Chunk n]
  C1 & C2 & Cn --> RS[Resolve entities]
  RS -->|awaiting_matches| R2{Review 2: missing rows and matches}
  R2 --> D[Diff against database]
  D -->|awaiting_commit| R3{Review 3: conflicts}
  R3 -->|commit| W[Batched commit]
  W --> B[Optional billing run]
```

1. **Upload** — `.xlsx`, `.xlsm` and `.csv` via the tus resumable protocol;
   legacy `.xls` is rejected with a "save as .xlsx" hint. An `Idempotency-Key`
   makes a retry return the same import. The file's SHA-256 refuses a second
   live import of the same file and cancels duplicates.
2. **Profile** — streams each sheet once, detects the header row, samples whole
   rows and distinct values across the sheet, prunes empty columns. A known
   header signature reuses its saved plan; otherwise one LLM call proposes one.
   If the LLM fails, the import falls back to an empty plan for manual mapping.
3. **Review 1 — plan (`awaiting_review`)** — per sheet the user edits the role
   (`records`, `continuation`, `skip`), header row, column targets, parsers,
   options and sheet defaults. A live preview runs the parsers over the saved
   samples and highlights errors.
4. **Split and chunk processing** — each records sheet is streamed once into
   gzipped CSV chunks of 5,000 rows (configurable). Parallel jobs parse and
   validate rows deterministically, record issues (`needs_review`/`error`)
   without failing the whole import, and stage rows in one statement per chunk.
5. **Resolve and Review 2 (`awaiting_matches`)** — distinct normalized names
   become matches with trigram suggestions. The user links to an existing
   entity, creates a new one, or merges two names from the file. A separate
   stage fixes or skips bad rows. Starting the diff requires no pending match
   and required create attributes (client fee %, candidate first/last name and
   main role).
6. **Diff** — groups rows into records by natural key, merges per field, writes
   `within_file` conflicts for disagreements inside the file, snapshots the
   database values it saw, writes `db_vs_file` conflicts, and blocks records
   that would violate database rules.
7. **Review 3 — conflicts (`awaiting_commit`)** — take file or keep database,
   per conflict or in bulk, and pick a value for within-file conflicts. Empty
   cells never clear data. If targets changed after the diff, records are
   marked stale and sent back for another look.
8. **Commit** — one committer at a time; creates new clients, candidates and
   account managers, applies fills, then upserts records in batches of 1,000
   (configurable). A failed batch returns to `awaiting_commit` and resumes from
   uncommitted records; one bad import never blocks the others. The final
   report lists created/linked entities, not-imported rows and reasons.

Durability details: unique jobs, compare-and-set transitions, bounded retries,
heartbeats, a watchdog for stuck imports, and cancel allowed anywhere except
mid-commit.

### Billing

- A **billing run** (`POST /billing-runs`) runs as a River job: creates or
  recalculates open invoices for unbilled placements and due subscriptions,
  never touching issued or paid invoices. It can optionally run after an
  import commit via `BILLING_RUN_AFTER_IMPORT` (off by default). A daily
  schedule is still a TODO.
- One pure evaluation function produces each invoice's **missing items**,
  **rule checks** and derived status:
  `blocked → ready_for_review → issued → paid`. Overdue is derived. Settled
  invoices report nothing missing.
- **Per-client rules** are ordered no-code blocks that must all pass: billing
  date offset, payment terms, require PO, require external ID, courtesy copies.
  A client also chooses its invoice template.
- **What's missing** can be data Gyver owns (e.g. placement RAL, saved back to
  the source record), data stored only on that invoice (e.g. CRM ID, custom
  template fields), or client setup (rules/template not configured, linking to
  the client's Rules tab).
- **Manual invoices** can be created from chosen placements and optionally the
  monthly subscription, and placements can be added or removed while the
  invoice is open.
- **Issuing** (`POST /invoices/{id}/send`) assigns the invoice number, computes
  the due date, renders the PDF once and stores it. There is no email delivery;
  `delivery.status` stays `not_sent`.
- **PDF rendering** has a pure-Go fallback and can optionally use headless
  Chromium when `CHROME_BIN` is set.

### Invoice rules

**How rules are saved.** Rules are configured per client in the **Rules** tab
and stored in the `client_rule_sets` table: one row per client (`client_id`
primary key) holding the chosen `template_id`, an ordered `rules` JSONB array
of rule blocks and `updated_at`. A row is created on the first
`PUT /clients/{id}/rules`; its absence is what marks a client as "rules not
configured" (`GET /clients/{id}/rules` returns `configured: false` with an
empty list, and the clients list, dashboard and invoices flag it). The PUT
replaces the whole set atomically.

Each rule block has a UUID `id`, a `type` and type-specific fields:

| Type | Fields | Effect |
| --- | --- | --- |
| `billing_date` | `anchor` (`start_date` or `signed_at`), `offset_days` (-365..365) | Computes the billing date from each placement charge and blocks the invoice until it is reached. |
| `payment_terms` | `days` (28, 30 or 31) | Projects the due date as issue date (or today while open) plus `days`. |
| `require_po` | — | Requires the invoice PO number. |
| `require_external_id` | `key`, `label` | Requires a custom invoice field with that key. |
| `courtesy_copies` | `emails` | Declares email addresses that will receive a copy once email delivery exists. |

The block catalogue, its order and per-client limits (one `payment_terms`,
`billing_date` and `require_po`, up to three `require_external_id`) are served
by `GET /rule-types`. Saving validates every block strictly (known type,
allowed keys only, valid emails, field key pattern, label and integer ranges),
preserves the array order, recalculates all open invoices for that client in
the same transaction and emits `changed` events. The frontend's drag-and-drop
builder edits a local draft, shows a plain-language readback and sends the PUT
only on save.

**How rules are used.** Rule results are never stored: every invoice read or
recalculation loads the client's `RuleSet` plus the invoice template (with
fallback to the client's template or the default) and runs the pure
`Evaluate` function in `internal/repository/invoice_eval.go`. It returns:

- `rule_checks` — one entry per rule in stored order (plus the built-in
  `client_configured` check), each with pass/fail and a human-readable
  message. `billing_date` fails when no anchor date exists or the computed
  date is in the future; `payment_terms` always passes and computes the due
  date; `courtesy_copies` reports the copy addresses; `require_po` and
  `require_external_id` pass only when the value is filled.
- `missing` — structured items the invoice still needs. An unconfigured
  client produces a `client_setup` item; failed `require_po` /
  `require_external_id` produce `invoice_field` items for the invoice form;
  required template fields and a missing placement RAL (`owned_field`, saved
  back to the placement) are added too. Duplicate keys are emitted once.
- Derived `billing_date`, `due_date` and `status`: issued and paid invoices
  stay as they are (and report nothing missing); an open invoice is `blocked`
  while any missing item exists or `billing_date` is not reached, otherwise
  `ready_for_review`.

The billing run, manual invoice creation, fills and rule/template edits all go
through this same evaluation, so rules produce the same status, missing list
and checks in the API, the review screens and issue validation.

### Events and frontend

- `GET /events` is one SSE stream with three frames:
  - stored `notification` events (review ready, done/failed, clients created,
    billing run finished) that replay after reconnecting;
  - transient `progress` counters for running imports;
  - transient `changed {resource, ids?}` events telling the browser to refetch
    affected queries.
- Notifications are inserted in the same transaction as the state change and
  published through Postgres `LISTEN/NOTIFY`. The frontend never depends on an
  event arriving: server queries are the truth, and reconnecting or returning
  to the tab refetches important data.
- The frontend is a **Nuxt 4 SPA** (`ssr: false`) using Nuxt UI 4 defaults,
  Pinia + Pinia Colada for cached server state, OpenAPI-generated TypeScript
  clients and `tus-js-client` for uploads. It talks only to the real Go API.

## Who does what

- **Admin user** — uploads workbooks, reviews the plan, matches and conflicts,
  fixes or skips bad rows, configures each client's rules/template, fills
  missing invoice data, creates invoices, issues them, marks them paid and uses
  the reports.
- **Go API (`gyver serve`)** — serves entity CRUD, import review endpoints,
  billing endpoints, tus uploads, notifications and SSE. It is the source of
  truth.
- **River workers (`gyver worker`)** — run profile, split, chunk processing,
  resolve, diff, commit, billing runs and periodic cleanup/watchdog jobs.
- **LLM** — any OpenAI-compatible endpoint, called only to profile an unknown
  sheet layout with strict JSON-schema output.
- **Nuxt SPA** — the single-page admin UI; it displays server state and submits
  actions, refreshing from server queries and SSE events.

There is no authentication yet: one shared workspace and notification feed.
Email delivery is not implemented yet — see [What's next](#whats-next).

## What is in the app

Sidebar: **Home · Imports · Invoices · Clients · Candidates · Templates ·
Settings · Reports**.

- **Home** — dashboard stat cards, a "Needs you" list with direct actions, the
  last billing run and "since your last visit".
- **Imports** — searchable/filterable list with resumable upload; the import
  page shows an 11-step stepper, live counters, all three review screens and
  the final report.
- **Invoices** — status tabs and filters, **New invoice**, **Calculate now**
  billing-run button, and the invoice editor with missing-item form, rule
  checks, editable lines/overrides with audit reason, notes/PO, preview, PDF
  download, issue/send and mark paid/unpaid.
- **Clients** — list with rules-missing filter, edit/delete, and details,
  placements and rules tabs. The Rules tab is a drag-and-drop rule builder with
  a plain-language readback and template selection.
- **Candidates** — list/search, incomplete flags (missing main role), edit
  slideover.
- **Templates** — create, edit, make default and delete invoice HTML templates
  with inserted fields, a charges block and custom fields, plus a live
  server-rendered preview.
- **Settings** — agency name, email, address, VAT number and logo.
- **Reports** — active placements, engineers at a client, fees due,
  subscriptions due, chase list, and a read-only relationship explorer for
  clients and candidates.

Current limitations / open items: no authentication, email delivery, fiscal
invoicing or daily scheduled billing run; demo-only "Accept all (demo)" buttons
remain in the review screens; list sorting/filtering is applied to the loaded
page where the API lacks sort/filter parameters. See
[`docs/project-reader.md`](docs/project-reader.md) for the full status, data
model, decisions and open items.

## Repository map

```
cmd/gyver/              Go binary: serve | worker | migrate | healthcheck
cmd/genfixtures/        deterministic fixture workbook generator
cmd/smokellm/           manual LLM smoke-test helper
internal/
  billing/              billing run job and invoice calculation
  pipeline/             import stages, parsers, plan model, reader, watchdog
  repository/           SQL with dbx: entities, invoices, templates, rules, reports, dashboard
  http/                 Echo server, middleware and handlers
  upload/               tus resumable uploads and hooks
  events/               notifications store, LISTEN/NOTIFY hub, SSE, changed events
  jobs/                 River client, queues, periodic jobs
  llm/                  OpenAI-compatible chat client
  invoicepdf/           PDF renderer (pure-Go fallback, optional Chromium)
  storage/              local storage driver behind the Storage interface
  telemetry/            PostHog client, tracing and allow-list
  db/                   pgx/dbx pool, transactions, migrations, test helper
  config/ apperr/       environment config and typed HTTP errors
migrations/             goose SQL migrations (copied into the image, not embedded)
testdata/fixtures/      best / typical / worst workbooks + expected JSON
frontend/               Nuxt 4 SPA (pages, components, composables, tests)
docs/project-reader.md  full project reader: data model, decisions, open items
openapi.yaml            core API contract
openapi.billing.yaml    billing API contract (x-modifies notes against openapi.yaml)
compose.yaml            full Docker dev stack
Dockerfile              Go API/worker/migrate image
frontend/Dockerfile     production SPA image
frontend/Dockerfile.dev hot-reload SPA image
```

For the complete architecture, table-by-table data model, state machines,
decisions and open items, read [`docs/project-reader.md`](docs/project-reader.md).

## What's next

Planned work that is not implemented yet:

- **Email sending and notifications** — notifications are currently in-app
  only (stored and streamed over SSE). Invoices are issued as PDFs with
  `delivery.status = not_sent`; there is no SMTP/provider integration,
  delivery retries or delivery tracking, and `courtesy_copies` addresses are
  not used to send anything yet.
- **Calendar system** — billing dates, due dates and placement dates are
  computed and shown on invoices, but there is no calendar view, reminders or
  schedule for upcoming billing/payment/chase events.
- **Template from PDF or images** — invoice templates are created by editing
  HTML with fields and a charges block; importing or generating a template
  from an existing PDF or image is not available.
- **Cronjob for auto issue** — there is no daily scheduled billing run and no
  automatic issuing of ready invoices. A billing run is triggered manually or
  optionally after an import commit; issuing is a manual action.
- **Authz** — there is no authentication or authorization: one shared
  workspace and notification feed, with no user accounts, roles, permissions
  or tenant isolation.

## Screenshots

Selected screens; the full set lives in
[`docs/screenshot/`](docs/screenshot/) (`app/`, `client/`, `import/`,
`invoices/`).

### Home and lists

![Home dashboard](docs/screenshot/app/home-01.png)

![Imports list](docs/screenshot/app/imports-list-01.png)

![Invoices list](docs/screenshot/invoices/list-all-01.png)

### Import flow

![Import plan review](docs/screenshot/import/plan-01.png)

![Import matches review](docs/screenshot/import/matches-list-01.png)

![Import conflicts review](docs/screenshot/import/conflicts-01.png)

![Import report](docs/screenshot/import/report-01.png)

### Clients and rules

![Client rules builder](docs/screenshot/client/acme-rules-01.png)

![Client details](docs/screenshot/client/acme-details-01.png)

### Invoices and templates

![Blocked invoice detail](docs/screenshot/invoices/detail-blocked-01.png)

![Ready invoice detail](docs/screenshot/invoices/detail-ready-01.png)

![Issued invoice detail](docs/screenshot/invoices/detail-issued-01.png)

![Template editor](docs/screenshot/app/template-editor-01.png)

### Reports and settings

![Reports active placements](docs/screenshot/app/reports-active-01.png)

![Settings](docs/screenshot/app/settings-01.png)
