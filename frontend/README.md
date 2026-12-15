# gyver frontend

Nuxt 4 SPA (Bun + Nuxt UI + Pinia/Pinia Colada). No SSR: the server only
ships the app shell (Nitro `bun` preset, port 3000).

## Running it

The repo's `compose.yaml` is the dev stack: `docker compose up -d --build frontend`
runs the Nuxt dev server (`Dockerfile.dev`) with hot reload on
http://localhost:3000, straight from the mounted source tree. Dependencies live
in the `frontend_node_modules` volume.

`frontend/Dockerfile` is the production image (`bun run build`, serves
`.output`); the compose file does not use it.

## Commands

Bun is the package manager and runtime, and **everything runs inside
Docker**, never on the host shell. Add `--user "$(id -u):$(id -g)" -e
HOME=/tmp` so no root-owned files land in the repo.

From the repo root:

```bash
# Unit tests (vitest)
docker run --rm --user "$(id -u):$(id -g)" -e HOME=/tmp -v "$PWD":/repo -w /repo/frontend oven/bun:1 bun run test

# Type check (vue-tsc via nuxi)
docker run --rm --user "$(id -u):$(id -g)" -e HOME=/tmp -v "$PWD":/repo -w /repo/frontend oven/bun:1 bun run typecheck

# Regenerate typed API clients from the OpenAPI contracts
# (../openapi.yaml -> app/types/api.d.ts, ../openapi.billing.yaml -> app/types/billing.d.ts)
docker run --rm --user "$(id -u):$(id -g)" -e HOME=/tmp -v "$PWD":/repo -w /repo/frontend oven/bun:1 bun run gen:api

# E2E vs a running stack (Playwright browsers are not in the Bun image):
#   docker run --rm --network host --user "$(id -u):$(id -g)" -e HOME=/tmp \
#     -v "$PWD":/repo -w /repo/frontend \
#     mcr.microsoft.com/playwright:v1.66.0-noble npx playwright test
# See "End-to-end smoke" below for the isolated stack this expects.

# Dev server (alternative to the compose dev profile)
docker run --rm --user "$(id -u):$(id -g)" -e HOME=/tmp -v "$PWD":/repo -w /repo/frontend -p 3000:3000 oven/bun:1 bun run dev
```

## Runtime config (env)

| Variable | Default | Meaning |
| --- | --- | --- |
| `NUXT_PUBLIC_API_URL` | `http://localhost:8080` | Base URL of the Go API. |
| `NUXT_PUBLIC_MOCK_BILLING` | `"false"` | When `"true"`, the mock layer fakes only the BILLING paths (`/dashboard`, `/invoices`, `/invoice-templates`, `/clients/{id}/rules`, `/billing-runs`, `/notifications/read*`, …); clients, notifications and placements are decorated pass-throughs to the real API. The env value arrives as a boolean in the Nuxt runtime config, and the code normalises it with `String(...) === 'true'`. Set to `"true"` in compose. **Keep it `"true"`**: flipping it to `"false"` today breaks billing pages and Home's invoice sources (or shows old-shape data), and every real client reads as needing billing rules, because the backend has not shipped the billing API yet. |
| `NUXT_PUBLIC_POSTHOG_KEY` | *(empty)* | PostHog project key; analytics stay off while empty. |
| `NUXT_PUBLIC_POSTHOG_HOST` | `https://eu.i.posthog.com` | PostHog host. |

While mock billing is on, the sidebar's **Mock billing** badge opens a menu with
**Reset mock data** (restores the seeded mock db and reloads the page).

## End-to-end smoke

`tests/e2e/import-smoke.spec.ts` drives the whole import flow against the real
Go backend: tus upload of `testdata/fixtures/best.xlsx`, plan review (the plan
is overwritten from `best.expected.json` through the API because the e2e stack
has no LLM), the first pending matches through the UI (`Create` attribute
form) with the rest bulk-decided through the API, diff, conflicts review,
commit, and the final report/entity-count checks.

It runs against a **standalone, isolated compose stack**
(`tests/e2e/compose.e2e.yaml`, project `gyver-e2e`) with its own volumes
(`e2e-pgdata`, `e2e-data`), its own throwaway Postgres credentials, and its
own published ports:

| Service | Host port | Notes |
| --- | --- | --- |
| `api` | `18080` | `LLM_BASE_URL` points at an unreachable localhost port on purpose: profiling falls back to an empty plan, which the test overwrites. |
| `frontend` | `13000` | Built from `frontend/`; `NUXT_PUBLIC_API_URL=http://localhost:18080`, mock billing off. |
| `postgres` | *(none published)* | Internal to the `gyver-e2e` project. |

**The user's dev stack is never touched.** This file is not an override of the
root `compose.yaml`: it never reads `.env`, uses different project/volume
names and different host ports, and must only ever be operated with
`-p gyver-e2e`. Never run it without the explicit project name, and only tear
down that project.

From the repo root (Docker only). The backend build is the **unconditional
first step**: a stale local image predating the current backend can serve
reports as `{"V":…}` instead of the real report object.

```bash
# 1. Always build the backend image fresh under the e2e tag first.
# (A stale gyver:dev can serve report bodies as {"V": …}.)
docker build -t gyver:e2e .
export GYVER_E2E_BACKEND_IMAGE=gyver:e2e

# 2. Start the isolated stack and build the test frontend image.
docker compose -p gyver-e2e -f frontend/tests/e2e/compose.e2e.yaml up -d --build
# wait until the api healthcheck is healthy:
docker compose -p gyver-e2e -f frontend/tests/e2e/compose.e2e.yaml ps

# 3. Run Playwright in the matching image (tag = installed @playwright/test).
docker run --rm --network host --user "$(id -u):$(id -g)" -e HOME=/tmp \
  -v "$PWD":/repo -w /repo/frontend \
  mcr.microsoft.com/playwright:v1.66.0-noble npx playwright test

# 4. Always tear down only the e2e project (even after a failure).
docker compose -p gyver-e2e -f frontend/tests/e2e/compose.e2e.yaml down -v
```

If a previous e2e stack was not torn down (or its volume was kept), a re-run
fails with `import cancelled while waiting for awaiting_review (profile)` —
that is the duplicate-dedupe path on an already-imported fixture. Run step 4
(`down -v`) before re-running.

Expected: `1 passed`. The fixture's ground truth is
`testdata/fixtures/best.expected.json` (40 clients, 478 candidates, 6 account
managers, 531 placements, 40 subscriptions). A fresh `e2e-pgdata` volume is
required per run; `down -v` resets it. Traces on failure land in
`test-results/` (ignored by git).

## Layout

Nuxt 4 structure: pages, layouts, components and composables live under
`app/`. Unit tests go in `tests/unit/**` (`bun run test` picks them up).
