# Gyver: a reader for the project

Read this first. It explains what Gyver is, what is built, how the data is modelled, and why the work is split into asynchronous stages. Source of truth for the HTTP shapes stays in the two OpenAPI files; the code is the truth for everything else. Last updated 2026-12-15.

Contents: 1. What it is · 2. Status · 3. Architecture · 4. Data model · 5. Breaking the problem: async and the import pipeline · 6. Billing · 7. Events · 8. Frontend · 9. Contracts and the mock · 10. Running and testing · 11. Decisions and their reasons · 12. Open items · 13. Glossary

---

## 1. What it is

An **invoicing back office for a recruiting agency**. The agency places engineers (**candidates**) at companies (**clients**). Money comes in two ways:

- **a success fee per placement**: the candidate's yearly salary (**RAL**) times the client's fee percentage;
- **a monthly subscription** some clients pay.

Today the team tracks all of this in Excel, and clients and account managers send spreadsheets in any layout: Italian or English headers, extra columns, several sheets, Italian number and date formats, title rows above the header. Gyver:

1. **Imports** those files into clean entities (reliably, even for 1M rows, never duplicating or silently overwriting anything);
2. **Calculates invoices** from the placements and subscriptions, using per-client rules and per-client invoice templates;
3. Lets a person **review, complete, issue and track** each invoice.

It is a school project with fake data, designed as if it were real: it must scale out horizontally and never quietly corrupt data. Auth, email delivery and fiscal invoicing (SdI, VAT) are out of scope.

Two rules shape everything:

- **A person decides, the machine proposes.** The LLM suggests how a sheet maps onto our fields; fuzzy search suggests which existing entity a name refers to. Nothing becomes data until a person has seen it.
- **The frontend only displays and submits.** All billing arithmetic (fees, totals, due dates, what is missing) happens on the backend.

## 2. Status

| Area | State |
|---|---|
| Import pipeline (upload, profile, plan, split, chunks, resolve, matches, diff, conflicts, commit) | **Done and tested** against fixtures; the LLM stage works but the free model used here is unreliable, so tests supply the plan |
| Entities CRUD (clients, candidates, account managers, placements, subscriptions) | **Done**. Placements now have a role, RAL must be > 0 |
| Billing configuration (settings, client rules, invoice templates, catalogue, sample preview) | **Done** |
| Invoices: read model, missing-item evaluation, fill, notes/PO, delete | **Done** |
| Billing run (the calculation), manual invoices, add/remove candidates | **Done** |
| Preview, PDF (stored), issue without email, paid flag | **Done** |
| Reports (subscriptions due, chase list), dashboard, `changed` events, read-all, `clients_created` | **Done** |
| Frontend (all pages) | **Done**, running against a **mock** of the billing contract plus the real API for entities and imports |
| Backend E2E with real `curl` (223 checks) | **Done**; the scripts and the report are kept locally, outside git, in `.opencode/plan/e2e/` and `.opencode/plan/2026-12-15-backend-e2e-report.md` |
| Frontend on the real billing backend (P8) | **Mostly done**: the wire names are switched (`main_role`, placement `role`, types regenerated). With `NUXT_PUBLIC_MOCK_BILLING=false` all pages load and the flows tried through the browser work (import, send, calculate now, new invoice, add candidate, manual placement). Still to do: make mock-off the compose default, remove the mock layers, delete the demo buttons |
| Invoice line editing (override an amount, reset it, manual lines) | **Not built** (the frontend shows the actions, the backend has no endpoints yet) |
| Email delivery | **Out of scope** (Send = issue: number plus stored PDF, delivery stays `not_sent`) |
| Daily scheduled billing run | **TODO** (marked `TODO(schedule)` in `internal/pipeline/jobs.go`) |

Rough size: about 25k lines of Go, 30k of Vue/TypeScript, 12 migrations, ~100 commits on `feat/frontend`. Frontend: 63 test files, 686 tests.

## 3. Architecture

```mermaid
flowchart LR
  B[Browser: Nuxt SPA] -->|REST + SSE| API[gyver serve: Echo v5]
  B -->|tus resumable upload| API
  API --> PG[(PostgreSQL 18)]
  W[gyver worker x N: River workers] --> PG
  W --> ST[(Storage: local disk or S3)]
  API --> ST
  W -->|one call per unknown sheet layout| LLM[OpenAI-compatible LLM]
  PG -. LISTEN/NOTIFY .-> API
  API -. SSE .-> B
```

- **One Go module, one binary, three subcommands.** `gyver serve` (HTTP API; with workers when asked), `gyver worker` (River workers only; run N of them to scale), `gyver migrate` (goose migrations; River's own tables through `rivermigrate`); `gyver healthcheck` is what the compose healthchecks call. `cmd/genfixtures` builds the synthetic spreadsheets, `cmd/smokellm` is a manual LLM smoke test.
- **PostgreSQL 18 is the only stateful dependency.** It holds the entities, the import working tables, **and the job queue** (River). No Redis, no broker. A job is inserted in the same transaction as the state change that causes it, so state and queue can never disagree.
- **Storage behind an interface** (`Put`, `Get` as a stream, `Delete`, `List`): local disk for dev; S3/MinIO needed once workers run on several machines. Holds uploads, CSV chunks and issued PDFs.
- **LLM**: any OpenAI-compatible endpoint (`LLM_BASE_URL`, `LLM_API_KEY`, `LLM_MODEL`). Used once per sheet layout, never per row.
- **Uploads**: the tus protocol (`tusd` mounted in Echo), so an interrupted 2 GB upload resumes.
- **Events**: Postgres `NOTIFY` from any process, `LISTEN` in every API process, fanned out to browsers over SSE (section 7).
- **Telemetry**: PostHog (backend events, errors, LLM calls) tied to the frontend's session.

Code map (backend):

| Path | What lives there |
|---|---|
| `cmd/gyver` | the binary: serve, worker, migrate |
| `internal/http`, `internal/http/handlers` | routes and handlers (`billing_*.go`, `imports_*.go`, `reports.go`, `dashboard.go`), validation helpers |
| `internal/repository` | all SQL (dbx): entities, invoices (`invoice_eval.go`, `invoice_render.go`, `invoice_issue.go`), templates, rules, reports, dashboard |
| `internal/pipeline` | the import stages (`profile`, `split`, `chunk`, `resolve`, `diff`, `commit_c1/c2`), parsers (`parse`), plan model (`plan`), reader, watchdog |
| `internal/billing` | the billing run (River worker and algorithm) |
| `internal/events` | SSE hub, notifications, `changed` events, progress |
| `internal/jobs` | River client setup |
| `internal/invoicepdf` | PDF renderer interface: pure-Go fallback, optional headless Chromium |
| `internal/upload`, `internal/storage`, `internal/llm`, `internal/telemetry`, `internal/db`, `internal/config`, `internal/apperr` | infrastructure |
| `migrations/` | goose SQL (not embedded; the image copies them to `/migrations`) |
| `testdata/fixtures` | synthetic xlsx files with their expected results |

## 4. Data model

### 4.1 Business entities

```mermaid
erDiagram
  clients ||--o{ placements : "has"
  candidates ||--o{ placements : "placed through"
  account_managers ||--o{ placements : "owns"
  clients ||--o{ subscriptions : "pays"
  clients ||--o{ invoices : "billed by"
  invoices ||--o{ invoice_charges : "contains"
  placements ||--o| invoice_charges : "billed once"
  subscriptions ||--o{ invoice_charges : "billed per period"
  clients ||--o| client_rule_sets : "configured by"
  invoice_templates ||--o{ client_rule_sets : "renders"
  invoice_templates ||--o{ invoices : "renders"
  billing_runs ||--o{ invoices : "calculated"
```

| Table | Meaning and the rules that matter |
|---|---|
| `clients` | Company. `fee_percentage numeric(5,2)` default for its placements. `billing_config jsonb` (courtesy emails, requires PO, delivery). |
| `candidates` | Engineer. `first_name`, `last_name`, `birth_date`, `nationality`, **`main_role`** (the candidate's own role; was `role`). `name_key` makes names order-insensitive. |
| `account_managers` | The agency's people. Unique lower-case `email`. |
| `placements` | **The relation candidate-client, and the billable unit.** `client_id`, `candidate_id`, `account_manager_id`, `signed_at`, `start_date`, `end_date`, `ral numeric(12,2)` (nullable: files may lack it; the API requires it > 0 on create), `fee_percentage` (copied from the client when omitted), **`role`** (what the candidate does in this placement). |
| `subscriptions` | `client_id`, `amount`, `renewal_day` 1 to 28, `status` active or cancelled, `started_at`, `cancelled_at`. |
| `invoices` | One invoice. `kind` placement, subscription, both or manual. `status` blocked, ready_for_review, issued, paid. `billing_date`, `due_date`, `period_start/end` (subscriptions), `po_number`, `notes`, `audit_reason`, `template_id`, `fields jsonb` (values of the template's custom fields), `missing jsonb` (persisted result of the evaluation), delivery columns, `paid_at`, `pdf_key`, `import_job_id`, `billing_run_id`, `calculated_at`. `number` is assigned at issue time. |
| `invoice_charges` | One line. `placement_id` or `subscription_id` or neither (manual), `source`, `description`, **`amount` (null while the RAL is unknown)**, `calculation jsonb` (the explanation), `overridden`, `audit_reason`. |
| `invoice_counters` | Per-year counter behind the invoice numbers (`2026/0042`). |

### 4.2 Billing configuration and runtime

| Table | Meaning |
|---|---|
| `settings` | Singleton row: agency name, email, address, VAT number, logo (data URL). |
| `invoice_templates` | `body_html` with markers (`<span data-field="client.name">`, `<div data-block="charges">`), `fields jsonb` (custom fields: key, label, input kind, required), `is_default` (at most one, partial unique index). |
| `client_rule_sets` | One row per client **after its first save** (its existence means "configured"): `template_id`, `rules jsonb` (ordered blocks: `billing_date`, `payment_terms`, `require_po`, `require_external_id`, `courtesy_copies`). |
| `billing_runs` | One run of the calculation: trigger (manual, import_commit, schedule), status (queued, running, completed, failed), counts, error. A partial unique index allows only **one live run**. |
| `notifications` | Durable event feed (section 7). |

### 4.3 Import working tables

These hold a file's journey from upload to commit. They are owned by the pipeline; business tables are only read until the final commit stage.

| Table | Meaning |
|---|---|
| `import_jobs` | One import: status (the state machine below), counters, `file_sha256` (a partial unique index forbids two live imports of the same file), `upload_id`, `storage_key`, `report`, `error`. |
| `import_mappings` | Remembered sheet layouts: header signature to confirmed plan, so a known layout skips the LLM and the review. Only written when a person confirms a plan. |
| `import_sheets` | One per sheet: role (records, continuation, skip), header row, the **plan** (`plan`, `plan_original`, `plan_source`), samples, column stats. |
| `import_chunks` | One per 5,000-row slice of a sheet, with its status. |
| `staged_rows` | One per source row: parsed `data`, `extra`, `issues`, `status` (valid, needs_review, error, skipped), `placement_ready`, `subscription_ready`, `row_hash`. |
| `import_matches` | One per **distinct** client, candidate or account-manager name in the file, with fuzzy `suggestions` and a `decision` (pending, link, create, merge). Also holds the merged attributes and the `expected` snapshot. |
| `import_records` | The deduplicated records to write (placements, subscriptions), keyed by natural key, with `target_id`, `expected` snapshot, `stale`, `blocked_reason`, `committed_at`. |
| `import_conflicts` | Disagreements: `within_file` (the file says two things) and `db_vs_file` (database and file differ), each with its owner and the user's decision. |

### 4.4 Invariants worth knowing

- **Natural keys make everything idempotent.** Placements: `(client, candidate, signed_at)`; subscriptions: `(client, started_at)`. Upserts on these keys are why a retried batch never duplicates.
- **A fee is billed once.** `invoice_charges.placement_id` is UNIQUE: the database itself forbids billing a placement twice.
- **Same candidate, same client, several times:** allowed, but each needs a different role. Enforced by a unique index on `(client, candidate, lower(btrim(role)))` plus an API check that also sees the **effective role** (`COALESCE(placements.role, candidates.main_role)`), because imported placements have no role of their own and show the candidate's.
- **Money is `numeric(12,2)` and strings on the wire**, percentages `numeric(5,2)`; all arithmetic in SQL or `decimal`, never float. Fee = RAL × percentage ÷ 100, rounded half up.
- **Names are matched by normalising SQL functions** (`norm_company`, `norm_person`, `norm_am`: lower-case, unaccent, punctuation and legal suffixes stripped, person tokens sorted), with `pg_trgm` for suggestions. Normalisation is never stored on staging rows.
- **IDs are UUIDv7**, so they sort by time (also used as SSE ids).
- **Placement status is derived from dates** (active = started and not ended), never stored.

### 4.5 State machines

Import (`import_jobs.status`):

```mermaid
stateDiagram-v2
  [*] --> uploaded
  uploaded --> profiling
  profiling --> awaiting_review: plan ready
  awaiting_review --> splitting: confirm
  splitting --> processing
  processing --> resolving: last chunk done
  resolving --> awaiting_matches
  awaiting_matches --> diffing: diff
  diffing --> awaiting_commit
  awaiting_commit --> commit_queued: commit
  commit_queued --> committing
  committing --> completed
  committing --> awaiting_commit: failed or stale records
  awaiting_commit --> awaiting_matches: reopen
  profiling --> cancelled: duplicate file or cancel
  profiling --> failed
```

The three `awaiting_*` states wait for a person. Everything else is a background job. `cancelled` is reachable from any state except `committing`.

Invoice: `blocked` (something is missing) to `ready_for_review` (nothing missing) to `issued` (number and PDF) to `paid` (and back to issued). The status is **derived** by the evaluation, except issued and paid, which are set by actions.

## 5. Breaking the problem: async and the import pipeline

### 5.1 The principle

Three things make an import hard: files are **large**, an LLM is **slow and unreliable**, and the data needs **human judgement**. The design separates them.

1. **Separate "propose" from "execute".** The LLM runs once per unknown sheet layout and only produces a *plan* (which column is which field, which parser). Everything that touches values (dates, Italian numbers, percent scales, names) is deterministic Go code, the same code the review screen uses for its live preview. A wrong LLM answer costs a correction in review, never bad data.
2. **Cut at the human decision points.** Each of the three reviews is a persisted state (`awaiting_*`). No process ever waits for a person: the job ends, the state is saved, a notification is sent, and the next action starts a new job. The user can close the tab and return tomorrow.
3. **Cut the data, not the code.** An xlsx cannot be read from the middle, so a *split* stage streams each sheet once into 5,000-row CSV chunks; one job per chunk then runs in parallel on any number of workers. Memory stays flat, a failed chunk is redone alone, scaling is "add workers".
4. **Cut writes into short idempotent transactions.** No giant transaction: the commit is a sequence of small batches, each keyed on natural keys, each safe to redo.
5. **Make state transitions atomic with their consequences.** A transition, the insert of the next job and the notification happen in **one transaction**. A state is never ahead of or behind its job.

### 5.2 The pipeline, stage by stage

```mermaid
flowchart LR
  U[Upload tus] --> P[Profile]
  P -->|awaiting_review| R1{{Review 1: the plan}}
  R1 --> S[Split]
  S --> C1[Chunk 1] & C2[Chunk 2] & Cn[Chunk n]
  C1 & C2 & Cn --> RS[Resolve]
  RS -->|awaiting_matches| R2{{Review 2: matches and rows}}
  R2 --> D[Diff]
  D -->|awaiting_commit| R3{{Review 3: conflicts}}
  R3 --> CM[Commit in batches]
  CM --> BT[Billing trigger, optional]
```

| Stage | What it does | Why it is shaped this way |
|---|---|---|
| **Upload** | tus resumable upload; on the last byte one transaction creates `import_jobs` and enqueues Profile; the import id comes back in `Gyver-Import-Id`. | The HTTP request never does the work. Re-selecting the same file resumes it. The same idempotency key returns the same import. |
| **Profile** | Streams each sheet once: finds the header row, signature, reservoir-samples whole rows and distinct values per column, prunes empty columns. If the signature is remembered, reuse the plan; else **one LLM call per sheet**. First step hashes the file; a live import with the same hash cancels this one with `duplicate_upload`. | Samples come from the whole sheet, not just the top, so sparse columns are seen. The LLM never sees more than a few dozen cells. |
| **Review 1: plan** | The person edits the plan (`PUT /plan`) and confirms. Confirm refuses a records sheet that maps nothing. | The cheapest place to catch a mapping mistake, before any heavy work. |
| **Split** | Streams records sheets once into gzipped CSV chunks (only the mapped columns), then in one transaction sets the chunk total, status `processing` and **bulk-inserts one chunk job per chunk**. | A crash cannot leave chunk jobs for a split that will run again. |
| **Chunk (parallel)** | Per chunk: parse and validate each row (issues recorded, never fatal), compute `row_hash`, and in **one transaction** replace the chunk's staged rows, count it done, and (for the chunk that brings the counter to the total) move the import to Resolve. | Row lock on the counter serialises chunks, so exactly one sees "I am last". No trigger needed. A retry redoes the chunk whole. |
| **Resolve** | Set-based over **distinct** names (1M rows, 300 clients means 300 decisions): create one `import_matches` row per distinct normalised key with trigram suggestions and a suggested decision. | Matching is the person's call; the system only ranks. Exact matches come pre-selected but still visible. |
| **Review 2: matches and rows** | Decide link, create or merge for every match; fix or skip bad rows. `POST /diff` is refused while a match is pending or a create lacks required attributes (client fee %, candidate first and last name, **main role**). | Names spelt differently never silently create duplicates. |
| **Diff** | Builds `import_records` (rows grouped by natural key, merged per field), finds existing targets, **snapshots** what it saw (`expected`), and writes conflicts: `within_file` (file disagrees with itself) and `db_vs_file` (pre-selected `take_file`). Pre-checks the post-commit result against NOT NULL and CHECK rules and blocks records that would break them. | Only after matches are decided can duplicates and targets be determined. The snapshot is what makes the commit safe against concurrent edits. |
| **Review 3: conflicts** | Pick a value per conflict. With zero conflicts it is just a summary (to create, to update, not imported, already invoiced, blocked). | An import never overwrites a value without a person seeing it first. An empty cell never clears data. |
| **Commit** | **C0** one committer at a time (unique index). **C1** re-check, create new clients, candidates and account managers, apply fills. **C2** records in batches of 1,000: lock targets in id order, compare with the snapshot (changed since the diff means `stale`, skipped), upsert on natural keys, record fees already invoiced as issued invoices. **C3** finish: `completed`, or back to diff for stale records. | Short transactions mean the rest of the app keeps working during a 1M-row import. Redoing a batch is harmless. One bad record is isolated by retrying the batch record by record with savepoints. |

### 5.3 Failure model

- **Compare-and-set transitions**: `UPDATE … WHERE status = $expected`. Zero rows changed means `409 wrong_state`, never a stage started twice.
- **Unique jobs**: stage jobs unique by `(import, stage)`; chunk jobs by `(import, sheet, chunk)`.
- **Idempotent stages**: every stage can be re-run safely, so River's rescuer can resurrect a dead worker's job.
- **Bounded retries**: each job kind has `MaxAttempts`; on the **final** attempt the worker ends the stage cleanly in one transaction with its notification (`failed` before commit; **back to `awaiting_commit`** during commit, so one bad import never blocks the others and committed work stays committed).
- **Heartbeats and a watchdog**: long stages touch `updated_at`; a periodic job returns an import to a safe state if it is in a working state with no heartbeat **and** no live job.
- **Cancel** is allowed anywhere except mid-commit; entities already created stay, and are reported.
- **The user can always find their work**: `GET /imports?needs_action=true`, independent of any notification arriving.

### 5.4 Billing is asynchronous too, on the same machinery

`POST /billing-runs` returns `202` at once; a River job does the calculation; at most one run is live (`409 billing_run_running`). After an import commit a run can start automatically, behind `BILLING_RUN_AFTER_IMPORT` (off by default). A daily schedule is a TODO.

## 6. Billing

### 6.1 The calculation

A **billing run** (`internal/billing`):

1. **Placements**: take every placement that has started and has no invoice charge, group by client. If the client already has an *open* placement invoice, add the new charges to it; otherwise create a new invoice.
2. **Subscriptions**: for each active subscription with no invoice for the current month, create a subscription invoice (period = the month).
3. **Recalculate** every other open invoice. Issued and paid invoices are **never touched**.
4. Count created, recalculated, unchanged, blocked, ready; send `billing_run_completed` (or `failed`).

It is idempotent: a second run right after creates nothing.

### 6.2 Evaluation: "what is missing"

One pure function (`Evaluate`, in `internal/repository/invoice_eval.go`, unit-tested without a database) produces, for any invoice, its **missing items**, its **rule checks** and its derived **status**. It runs on every read and every change.

An invoice is **blocked** when any of these holds: the client has no saved rules; a `require_po` or `require_external_id` rule is not satisfied; a required custom field of the template is empty; a placement has no RAL; or the `billing_date` rule has not been reached (placement date plus offset; with several placements the latest date counts). Otherwise it is **ready_for_review**. `payment_terms` projects the due date (issue date plus 28, 30 or 31 days). Settled invoices (issued, paid) report nothing missing.

`POST /invoices/{id}/fill` writes the missing values (a placement's RAL, a custom field, the PO number), then recalculates. A client's missing rules are not fillable on the invoice: they are saved with `PUT /clients/{id}/rules`, which re-evaluates all of that client's open invoices.

### 6.3 Manual invoices

`POST /invoices` creates an invoice for a client from chosen placements and optionally the monthly subscription; `POST/DELETE /invoices/{id}/placements` change it while open. Placements normally come from imports; a **manual placement** (`POST /placements`) exists for special cases and the UI asks the user to confirm each time.

### 6.4 Issue, PDF, paid

`POST /invoices/{id}/send` **issues**: assigns the next number (`YYYY/NNNN`), computes the due date, renders the PDF once and stores it. The PDF endpoint serves the stored file. There is **no email** by decision; `delivery.status` stays `not_sent`. The renderer is an interface: a pure-Go fallback always works; headless Chromium is used only when `CHROME_BIN` is set. `mark-paid` and `mark-unpaid` toggle issued and paid.

## 7. Events

Three kinds, on one SSE stream (`GET /events`):

| Event | Stored? | Purpose |
|---|---|---|
| `notification` | **Yes** (`notifications`), with a time-sortable id | Things a person should know: review ready, import done or failed, duplicate upload, clients created, billing run done. Replayed after a disconnect. |
| `progress` | No | Live counters of a running import, at most one per second. Missing one costs nothing (`GET /imports/{id}`). |
| `changed` `{resource, ids?}` | **No, never replayed** | "Something you may be showing changed" (invoices, clients, dashboard, billing_runs, templates). The browser refetches. Published through Postgres `NOTIFY`, so API and worker processes both emit them. |

Delivery: the writer inserts the notification in its transaction and calls `pg_notify`; Postgres delivers only if the transaction commits (no phantom events). Each API process holds one `LISTEN` connection. On connect the handler **subscribes first, then replays** stored notifications newer than the cursor, then streams live, skipping ids already replayed, so nothing falls in the gap. The cursor is the `Last-Event-ID` header or `?last_event_id=` (the header wins); without one, every stored notification is replayed. `GET /events/jobs/{id}` is the same for one import.

**Server state is the truth.** The frontend never depends on an event arriving: events only trigger refetches, and a reconnect or a tab becoming visible refetches the vital queries anyway.

## 8. Frontend

Nuxt 4 SPA, **Nuxt UI 4 defaults only** (no custom design system), Pinia plus Pinia Colada for server state, MSW for the mock. Folder `frontend/`.

| Page | What it does |
|---|---|
| Home | Counters from `GET /dashboard`, what needs the user, last billing run, Calculate now. |
| Imports | List with upload; the **flow page** drives the pipeline: stepper (11 steps, derived from server status), plan review, matches review (two stages, link/create/merge tabs, drafts saved locally), conflicts review, report. |
| Invoices | Tabbed list (blocked, ready, issued, overdue, paid, all) with filters; New invoice (client, then candidates, then subscription); invoice page with facts, missing form, rule checks, lines, delivery, notes/PO, live preview, Send / Mark paid. |
| Clients | List; detail with details form, Placements tab (add placement), Rules tab (drag-and-drop blocks, template choice). |
| Candidates | List with "no main role" flags and an Incomplete tab; edit panel. |
| Templates | List (Make default); editor with a rich-text body, fields as chips, custom fields and catalogue panels, live server-rendered preview. |
| Reports | Active placements, engineers at a client, fees due, subscriptions due, chase list, relationship tree. |
| Settings | Agency details and logo. |

Shared building blocks (`components/shared`): `DataTable` (sortable on the loaded page, row click, optional chevron), `ListToolbar`, `ListSearch`, `PageHeader`. Conventions: every list page uses them so pages feel identical; money and percentages stay strings; the route holds filter and page state.

## 9. Contracts and the mock

There are **two OpenAPI files**:

- `openapi.yaml`: the API the backend served before billing (entities, imports, events). Still the base.
- `openapi.billing.yaml`: the **billing contract**, written first and used by the frontend before the backend existed. Paths and schemas carry `x-modifies` notes naming what they change in `openapi.yaml`. The backend now implements it (see section 2).

Because the billing backend arrived after the frontend, the browser runs a **mock** (MSW, `frontend/app/mocks`, switched by `NUXT_PUBLIC_MOCK_BILLING`): it **owns** the new billing paths, **decorates** real clients and placements without logic, and passes everything else (entities, imports, events) through to the real API. Two documented exceptions let the mock compute: invoices created by `POST /invoices` (derived from the template and submitted values) and the RAL arithmetic on them. The mock keeps its state in `localStorage` ("Reset mock data" in the sidebar clears it).

**Switching over (P8).** The wire names are already switched on `main`: `role` became `main_role` on candidates (and `candidate.main_role` as an import target and match attribute), and placements carry their own `role`, sent by the placement form and stored by the backend. The two sides must be deployed together: a frontend from before this change and a backend after it (or the reverse) disagree on exactly those fields. To run the real billing backend, rebuild all images and set `NUXT_PUBLIC_MOCK_BILLING=false`.

## 10. Running and testing

- **Dev stack**: `docker compose up -d` runs postgres, migrate, api (:8080), worker, frontend dev server with hot reload (:3000, mock on) and ollama. `compose.yaml` builds `frontend/Dockerfile.dev`.
- **Go tests** need the compose Postgres (`dbtest` clones a template database per test; it never touches the dev data). Run Go only inside Docker, e.g. `docker run --rm --network host -v "$PWD":/src -w /src -v gyver-gomod:/go/pkg/mod -e GOFLAGS=-buildvcs=false golang:1.27 go test ./...`.
- **Frontend**: `bun run test` (vitest) and `bun run typecheck`, also through Docker (`oven/bun:1`).
- **Backend E2E**: bash and curl scripts that build the image, start an isolated stack (own Postgres on its own port, LLM pointed at a dead address, plan supplied through `PUT /plan`) and run the full flow, including SSE capture and replay checks. Results: 223 checks, 0 failing.
- **Fixtures**: `testdata/fixtures/{best,typical,worst}.xlsx` with `*.expected.json`, generated by `cmd/genfixtures`.

## 11. Decisions and their reasons

- **Postgres as queue and store** (River): transactional enqueue, no broker to run, no dual-write bugs.
- **LLM once per layout, plan reviewed by a person, mapping remembered**: cost, speed, and a reviewable artefact instead of a black box.
- **Split then chunk**: xlsx is not seekable; one pass, then parallel, resumable pieces.
- **No big commit transaction**: locks, deadlocks and total loss on failure; short idempotent batches with a stale check instead.
- **Fee billed once = database constraint**, not application logic.
- **The user decides every match and every overwrite**; defaults are pre-selected but visible.
- **Role lives on the placement, the candidate keeps a main role** (renamed `main_role`): the same engineer can hold different roles at the same client.
- **RAL must be greater than 0 on create**, nullable only for imported rows (filled later on the invoice).
- **PDF produced and stored at issue time; no email**: simple, auditable, and delivery can be added later without touching issuing.
- **Billing run after import is a switch, default off**: it was not worth the risk for the demo.
- **Frontend never computes billing**, so there is one place where money is calculated.

## 12. Open items

- Make mock-off the dev default and remove the mock layers resource by resource; delete the demo "Accept all" buttons (`grep -rn 'TODO(demo)' frontend`).
- Invoice line editing: override an amount (with audit reason), reset it, manual lines.
- Email delivery (SMTP, delivery job, `invoice_sent` notifications; the enum values already exist).
- Daily scheduled billing run.
- Backend sort and filter parameters (tables sort only the loaded page; the candidates "Incomplete" tab filters only the loaded page).
- Template fields for invoice notes and PO number (stored and editable, but not printable from a template yet).
- When a candidate is created in the matches review, the Main role is typed by hand even if the file has a mapped role column (the diff gate requires it; the file's value is used at commit): prefill it from the file.
- The import report lists created entities as `Client 01a2782b` (ids, not names).
- Update the stale frontend e2e (`frontend/tests/e2e/import-smoke.spec.ts`).
- The free OpenRouter model is not usable for profiling (truncated JSON); a stronger model or the local Ollama is needed for real plans.

## 13. Glossary

- **Placement**: a candidate placed at a client; the unit a success fee is billed on.
- **RAL**: the candidate's yearly gross salary, the base of the fee.
- **Plan**: the proposed mapping of a sheet's columns to fields and parsers.
- **Match**: the decision about one distinct name in a file: link to an existing entity, create, or merge with another name in the file.
- **Record**: a deduplicated placement or subscription ready to be written.
- **Conflict**: a field where the file disagrees with itself or with the database.
- **Stale**: a target changed after the diff; the commit skips it and sends it back for another look.
- **Open invoice**: blocked or ready_for_review. **Settled**: issued or paid.
- **Billing run**: the calculation job that creates and recalculates invoices.
