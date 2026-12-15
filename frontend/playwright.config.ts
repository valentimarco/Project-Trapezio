import { defineConfig } from '@playwright/test'

/**
 * Playwright config for the end-to-end import smoke test.
 *
 * It expects the isolated `gyver-e2e` stack from
 * `tests/e2e/compose.e2e.yaml` to be up: the frontend on
 * http://localhost:13000 and the API on http://localhost:18080.
 */
export default defineConfig({
  testDir: './tests/e2e',
  fullyParallel: false,
  workers: 1,
  retries: 0,
  timeout: 15 * 60_000,
  reporter: 'list',
  use: {
    baseURL: 'http://localhost:13000',
    trace: 'retain-on-failure',
  },
})
