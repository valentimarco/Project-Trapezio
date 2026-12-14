# gyver frontend

Nuxt 4 SPA (Bun + Nuxt UI + Pinia/Pinia Colada). No SSR: the server only
ships the app shell (Nitro `bun` preset, port 3000).

## Running it

Two compose services, **never both at once** (same port):

- **Prod-style**: `docker compose up -d frontend` — builds the image and
  serves `.output` on http://localhost:3000.
- **Dev**: `docker compose --profile dev up frontend-dev` — Bun dev server
  with hot reload on http://localhost:3000, straight from the source tree.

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

# E2E tests (Playwright; needs a playwright.config.ts and browsers, see tasks)
docker run --rm --user "$(id -u):$(id -g)" -e HOME=/tmp -v "$PWD":/repo -w /repo/frontend oven/bun:1 bun run e2e

# Dev server (alternative to the compose dev profile)
docker run --rm --user "$(id -u):$(id -g)" -e HOME=/tmp -v "$PWD":/repo -w /repo/frontend -p 3000:3000 oven/bun:1 bun run dev
```

## Runtime config (env)

| Variable | Default | Meaning |
| --- | --- | --- |
| `NUXT_PUBLIC_API_URL` | `http://localhost:8080` | Base URL of the Go API. |
| `NUXT_PUBLIC_MOCK_BILLING` | `"false"` | When `"true"`, the app serves mock data instead of the API. Read it as a string and compare with `=== 'true'`. Set to `"true"` in compose. |
| `NUXT_PUBLIC_POSTHOG_KEY` | *(empty)* | PostHog project key; analytics stay off while empty. |
| `NUXT_PUBLIC_POSTHOG_HOST` | `https://eu.i.posthog.com` | PostHog host. |

## Layout

Nuxt 4 structure: pages, layouts, components and composables live under
`app/`. Unit tests go in `tests/unit/**` (`bun run test` picks them up).
