import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { expect, test, type APIRequestContext, type Page } from '@playwright/test'
import type { ImportJob, Match, MatchEntity, PlanSheet, SheetPlan } from '../../app/types'
import { expectedPlanFor, type ExpectedFile, type ExpectedSheet } from './expectedPlan'

/**
 * End-to-end smoke test of the whole import flow against the real Go
 * backend, in the isolated gyver-e2e stack.
 *
 * Everything goes through the UI except two documented shortcuts:
 *  - the plan overwrite (PUT /imports/{id}/plan) so the test does not depend
 *    on an LLM answer (the stack has no LLM and the profile stage falls back
 *    to an empty plan);
 *  - the bulk Create decisions on the remaining pending matches (after the
 *    first three are driven through the UI, including the attribute form).
 */

const API_URL = process.env.E2E_API_URL ?? 'http://localhost:18080'
const REPO_ROOT = fileURLToPath(new URL('../../../', import.meta.url))
const FIXTURE_XLSX = `${REPO_ROOT}testdata/fixtures/best.xlsx`
const EXPECTED_JSON = `${REPO_ROOT}testdata/fixtures/best.expected.json`

const expectedFile = JSON.parse(readFileSync(EXPECTED_JSON, 'utf8')) as ExpectedFile
const expectedByName = new Map(expectedFile.sheets.map(sheet => [sheet.name, sheet]))

const PROFILE_TIMEOUT = 120_000
const SPLIT_RESOLVE_TIMEOUT = 300_000
const DIFF_TIMEOUT = 120_000
const COMMIT_TIMEOUT = 300_000

interface PlanPage {
  sheets: PlanSheet[]
  total: number
}

interface MatchPage {
  items: Match[]
  total: number
}

interface ConflictSummary {
  to_create: number
  to_update: number
  not_imported: number
  already_invoiced: number
  blocked: { reason: string; count: number }[]
}

interface ConflictPage {
  items: unknown[]
  total: number
  summary: ConflictSummary
}

interface ErrorEnvelope {
  error?: { code?: string; message?: string; details?: unknown }
}

/**
 * Expected 4xx responses on the real backend:
 *  - GET /dashboard is a billing-spec endpoint (openapi.billing.yaml) the Go
 *    backend does not serve yet; the app's shell queries it in the
 *    background, so it answers 404 while mock billing is off.
 */
function isExpectedApiFailure(method: string, status: number, pathname: string): boolean {
  return method === 'GET' && status === 404 && pathname === '/dashboard'
}

function log(message: string): void {
  console.log(`[e2e ${new Date().toISOString()}] ${message}`)
}

async function apiJson<T>(
  request: APIRequestContext,
  method: 'GET' | 'PUT' | 'POST',
  path: string,
  body?: unknown,
): Promise<{ status: number; data: T }> {
  const response = await request.fetch(`${API_URL}${path}`, {
    method,
    ...(body === undefined ? {} : { data: body }),
  })
  const data = (await response.json().catch(() => null)) as T
  return { status: response.status(), data }
}

async function getImport(request: APIRequestContext, id: string): Promise<ImportJob> {
  const { status, data } = await apiJson<ImportJob>(request, 'GET', `/imports/${id}`)
  expect(status, `GET /imports/${id}`).toBe(200)
  return data
}

async function waitStatus(
  request: APIRequestContext,
  id: string,
  wanted: string,
  timeout: number,
  label: string,
): Promise<ImportJob> {
  const deadline = Date.now() + timeout
  let last: ImportJob | null = null
  for (;;) {
    last = await getImport(request, id)
    if (last.status === wanted) return last
    if (last.status === 'failed' || last.status === 'cancelled') {
      throw new Error(`import ${last.status} while waiting for ${wanted} (${label}): ${last.error ?? 'no error'}`)
    }
    if (Date.now() > deadline) {
      throw new Error(`timed out after ${timeout}ms waiting for ${wanted} (${label}); status is ${last.status}`
        + (last.error ? `, error: ${last.error}` : ''))
    }
    await new Promise(resolve => setTimeout(resolve, 500))
  }
}

async function listPendingPage(request: APIRequestContext, id: string): Promise<MatchPage> {
  const { status, data } = await apiJson<MatchPage>(
    request,
    'GET',
    `/imports/${id}/matches?decision=pending&limit=200`,
  )
  expect(status, 'GET pending matches page').toBe(200)
  return data
}

const SURNAME_PARTICLES = new Set([
  'de', 'di', 'da', 'del', 'della', 'dei', 'lo', 'la', 'dal', 'van', 'von', 'mc',
])

/** Splits "First Last" back into the candidate's required attributes. */
function splitDisplayName(display: string): { first_name: string; last_name: string } {
  const tokens = display.trim().split(/\s+/).filter(Boolean)
  const units: string[] = []
  for (let i = 0; i < tokens.length; i++) {
    const token = tokens[i]!
    if (SURNAME_PARTICLES.has(token.toLowerCase()) && i + 1 < tokens.length) {
      units.push(`${token} ${tokens[i + 1]!}`)
      i++
    } else {
      units.push(token)
    }
  }
  if (units.length === 0) return { first_name: '', last_name: '' }
  if (units.length === 1) return { first_name: units[0]!, last_name: '' }
  return {
    first_name: units.slice(0, -1).join(' '),
    last_name: units[units.length - 1]!,
  }
}

function stringAttribute(match: Match, key: string): string {
  const value = (match.attributes as Record<string, unknown> | undefined)?.[key]
  return typeof value === 'string' && value.trim() !== '' ? value.trim() : ''
}

/** The bulk Create decision for one pending match (the required attributes only). */
function bulkCreateDecision(match: Match): Record<string, unknown> {
  if (match.entity === 'client') {
    return {
      match_id: match.id,
      decision: 'create',
      attributes: { fee_percentage: '15.00' },
    }
  }
  if (match.entity === 'candidate') {
    const split = splitDisplayName(match.source_display)
    const fromAttributesFirst = stringAttribute(match, 'first_name')
    const fromAttributesLast = stringAttribute(match, 'last_name')
    const first = fromAttributesFirst || split.first_name
    const last = fromAttributesLast || split.last_name
    if (!first || !last) {
      throw new Error(`cannot derive candidate names for match ${match.id} (${match.source_display})`)
    }
    return {
      match_id: match.id,
      decision: 'create',
      attributes: { first_name: first, last_name: last },
    }
  }
  return { match_id: match.id, decision: 'create', attributes: {} }
}

/** Bulk-decides every remaining pending match as Create through the API. */
async function bulkDecidePending(request: APIRequestContext, id: string): Promise<number> {
  let decided = 0
  for (let page = 0; page < 20; page++) {
    const pending = await listPendingPage(request, id)
    if (pending.items.length === 0) return decided
    const decisions = pending.items.map(bulkCreateDecision)
    const { status, data } = await apiJson<unknown>(request, 'PUT', `/imports/${id}/matches`, { decisions })
    if (status !== 200) {
      throw new Error(`bulk PUT matches failed with ${status}: ${JSON.stringify(data)}`)
    }
    decided += decisions.length
    log(`bulk-decided ${decisions.length} pending matches as create (${decided}/${Math.max(pending.total, decisions.length)} so far)`)
  }
  throw new Error('pending matches did not settle after 20 bulk pages')
}

/** Fills whatever Start diff still reports as missing (required create attrs). */
async function fixDiffBlockers(request: APIRequestContext, id: string, details: string[]): Promise<void> {
  log(`diff refused with ${details.length} reason(s):\n  - ${details.join('\n  - ')}`)
  // All required attributes a create needs, for every match that is not a link/merge.
  for (const entity of ['client', 'candidate', 'account_manager'] as MatchEntity[]) {
    const collected: Match[] = []
    for (let offset = 0; ; offset += 200) {
      const { status, data } = await apiJson<MatchPage>(
        request,
        'GET',
        `/imports/${id}/matches?entity=${entity}&limit=200&offset=${offset}`,
      )
      expect(status, 'GET matches for diff fix').toBe(200)
      collected.push(...data.items)
      if (offset + data.items.length >= data.total || data.items.length === 0) break
    }
    const decisions: Record<string, unknown>[] = []
    for (const match of collected) {
      if (match.decision === 'create') {
        const missing = details.some(line =>
          line.includes(`"${match.source_display}"`) && line.includes('missing'))
        if (!missing) continue
        const attrs: Record<string, string> = {}
        if (entity === 'client') attrs.fee_percentage = '15.00'
        if (entity === 'candidate') {
          const split = splitDisplayName(match.source_display)
          attrs.first_name = stringAttribute(match, 'first_name') || split.first_name
          attrs.last_name = stringAttribute(match, 'last_name') || split.last_name
        }
        decisions.push({ match_id: match.id, decision: 'create', attributes: attrs })
      } else if (match.decision === 'pending') {
        decisions.push(bulkCreateDecision(match))
      }
    }
    if (decisions.length) {
      const { status, data } = await apiJson<unknown>(request, 'PUT', `/imports/${id}/matches`, { decisions })
      if (status !== 200) throw new Error(`fix PUT matches failed with ${status}: ${JSON.stringify(data)}`)
    }
  }
  // Also handle anything still pending regardless of the message wording.
  await bulkDecidePending(request, id)
}

/** Clicks the visible Create button on one match card and saves the form. */
async function decideMatchThroughUi(
  page: Page,
  match: Match,
  importId: string,
  checkBody: boolean,
): Promise<void> {
  const card = page.locator(`[data-match-id="${match.id}"]`)
  await expect(card, `match card ${match.source_display}`).toBeVisible({ timeout: 30_000 })
  await card.getByRole('button', { name: 'Create', exact: true }).click()

  const form = card.locator('form')
  await expect(form).toBeVisible()

  if (match.entity === 'client') {
    const name = form.getByLabel('Name')
    if (await name.inputValue() === '') await name.fill(match.source_display)
    await form.getByLabel('Fee %').fill('15')
  } else if (match.entity === 'candidate') {
    const split = splitDisplayName(match.source_display)
    const first = form.getByLabel('First name')
    const last = form.getByLabel('Last name')
    const role = form.getByLabel('Role')
    if (await first.inputValue() === '') await first.fill(stringAttribute(match, 'first_name') || split.first_name)
    if (await last.inputValue() === '') await last.fill(stringAttribute(match, 'last_name') || split.last_name)
    if (await role.inputValue() === '') await role.fill('Developer')
  } else {
    const name = form.getByLabel('Name')
    if (await name.inputValue() === '') await name.fill(match.source_display)
  }

  const save = form.getByRole('button', { name: 'Save as new', exact: true })
  const [response] = await Promise.all([
    page.waitForResponse(resp =>
      resp.request().method() === 'PUT'
      && new URL(resp.url()).pathname === `/imports/${importId}/matches`),
    save.click(),
  ])
  expect(response.status(), 'PUT matches from the Create form').toBe(200)

  if (checkBody) {
    const body = response.request().postDataJSON() as {
      decisions?: Record<string, unknown>[]
    }
    expect(body.decisions, 'one decision in the PUT body').toHaveLength(1)
    const decision = body.decisions![0]!
    expect(decision.decision).toBe('create')
    expect(decision.attributes, 'create carries attributes').toBeTruthy()
    expect(typeof decision.attributes).toBe('object')
    expect(decision).not.toHaveProperty('matched_id')
    if (match.entity === 'client') {
      expect((decision.attributes as Record<string, unknown>).fee_percentage).toBe('15.00')
    }
    if (match.entity === 'candidate') {
      const attributes = decision.attributes as Record<string, unknown>
      expect(typeof attributes.first_name).toBe('string')
      expect(String(attributes.first_name)).not.toBe('')
      expect(typeof attributes.last_name).toBe('string')
      expect(String(attributes.last_name)).not.toBe('')
    }
  }

  // The pending filter refetches after the decision and the card disappears.
  await expect(card, `decided match card ${match.source_display} leaves pending`).toHaveCount(0, { timeout: 30_000 })
}

async function openEntityTab(page: Page, entity: MatchEntity): Promise<void> {
  const label = {
    client: 'Clients',
    candidate: 'Candidates',
    account_manager: 'Account managers',
  }[entity]
  await page.getByRole('tab', { name: new RegExp(`^${label}`) }).click()
}

test('the whole import flow completes against the real backend', async ({ page, request }) => {
  test.setTimeout(15 * 60_000)

  const pageErrors: Error[] = []
  const failedApiResponses: { url: string; status: number; method: string }[] = []
  page.on('pageerror', error => pageErrors.push(error))
  page.on('response', (response) => {
    const url = response.url()
    if (!url.startsWith(API_URL)) return
    if (response.status() >= 400) {
      const method = response.request().method()
      const pathname = new URL(url).pathname
      if (!isExpectedApiFailure(method, response.status(), pathname)) {
        failedApiResponses.push({
          url,
          status: response.status(),
          method,
        })
      }
    }
  })

  const timings: Record<string, number> = {}
  const phase = async <T>(name: string, fn: () => Promise<T>): Promise<T> => {
    const started = Date.now()
    log(`phase start: ${name}`)
    const result = await fn()
    const elapsed = Date.now() - started
    timings[name] = elapsed
    log(`phase done: ${name} (${(elapsed / 1000).toFixed(1)}s)`)
    return result
  }

  // ------------------------------------------------------------------ step 1
  await phase('upload', async () => {
    await page.goto('/imports')
    await expect(page.getByRole('heading', { name: 'Imports' })).toBeVisible()

    const fileInput = page.locator('input[type="file"]')
    await expect(fileInput).toHaveCount(1)
    await fileInput.setInputFiles(FIXTURE_XLSX)
    await page.waitForURL(/\/imports\/[0-9a-f-]{36}$/i, { timeout: 60_000 })
  })
  const importId = new URL(page.url()).pathname.split('/').filter(Boolean).at(-1)!
  log(`uploaded fixture, import id ${importId}`)

  // ------------------------------------------------------------------ step 2
  await phase('profile (plan review waiting)', async () => {
    await waitStatus(request, importId, 'awaiting_review', PROFILE_TIMEOUT, 'profile')
    await expect(page.locator('[data-step="plan"][data-state="waiting"]')).toBeVisible({ timeout: PROFILE_TIMEOUT })
  })

  await phase('plan overwrite + confirm', async () => {
    // Read every plan sheet (paged at the API's max 200) and overwrite each
    // plan from best.expected.json. Sheets not in the expected file become skip.
    const sheets: PlanSheet[] = []
    for (let offset = 0; ; offset += 200) {
      const { status, data } = await apiJson<PlanPage>(
        request,
        'GET',
        `/imports/${importId}/plan?limit=200&offset=${offset}`,
      )
      expect(status, 'GET /plan').toBe(200)
      sheets.push(...data.sheets)
      if (offset + data.sheets.length >= data.total || data.sheets.length === 0) break
    }
    expect(sheets.length, 'all sheets of best.xlsx').toBe(expectedFile.sheets.length)

    const sheetsBody = sheets.map((sheet) => {
      const expected = expectedByName.get(sheet.name) ?? ({
        name: sheet.name,
        role: 'skip',
        header_row: 0,
        columns: {},
        skip_reason: 'not in the fixture expected plan',
      } satisfies ExpectedSheet)
      return { sheet_id: sheet.id, plan: expectedPlanFor(sheet, expected) }
    })
    const { status, data: putResult } = await apiJson<{ warnings?: string[] }>(
      request,
      'PUT',
      `/imports/${importId}/plan`,
      { sheets: sheetsBody },
    )
    expect(status, `PUT /plan warnings: ${JSON.stringify(putResult)}`).toBe(200)
    expect(putResult.warnings ?? [], 'PUT /plan warnings').toEqual([])

    // Reload: the editor shows the saved plan; probe one column of the first sheet.
    await page.reload()
    await expect(page.locator('[data-step="plan"][data-state="waiting"]')).toBeVisible({ timeout: 30_000 })
    await expect(page.getByRole('button', { name: 'Confirm plan' })).toBeVisible({ timeout: 30_000 })
    const firstSheet = sheets[0]!
    const probe = sheetsBody[0]!.plan.columns.find(column => column.target !== 'ignore' && column.target !== 'extra')
    expect(probe, 'a mapped probe column on the first sheet').toBeTruthy()
    const probeRow = page.locator('table tbody tr').filter({ hasText: probe!.header }).first()
    await expect(probeRow, `plan editor row for ${firstSheet.name} / ${probe!.header}`).toBeVisible()
    await expect(probeRow).toContainText(probe!.target)

    const [confirmResponse] = await Promise.all([
      page.waitForResponse(resp =>
        resp.request().method() === 'POST'
        && new URL(resp.url()).pathname === `/imports/${importId}/confirm`),
      page.getByRole('button', { name: 'Confirm plan' }).click(),
    ])
    expect(confirmResponse.status(), 'POST /confirm').toBe(202)
  })

  // ------------------------------------------------------------------ step 3
  await phase('split + chunks + resolve (matches review waiting)', async () => {
    await expect(page.locator('[data-step="matches"][data-state="waiting"]')).toBeVisible({ timeout: SPLIT_RESOLVE_TIMEOUT })
    await waitStatus(request, importId, 'awaiting_matches', SPLIT_RESOLVE_TIMEOUT, 'resolve')
  })

  const uiDecided = await phase('first pending matches through the UI', async () => {
    const pending = await listPendingPage(request, importId)
    log(`pending matches after resolve: ${pending.total} (first page ${pending.items.length})`)
    const chosen = pending.items.slice(0, 3)
    if (chosen.length === 0) {
      throw new Error('no pending matches after resolve; cannot exercise the match Create form through the UI')
    }
    let currentEntity: MatchEntity | null = null
    for (let index = 0; index < chosen.length; index++) {
      const match = chosen[index]!
      if (match.entity !== currentEntity) {
        await openEntityTab(page, match.entity)
        currentEntity = match.entity
      }
      log(`UI create match ${index + 1}/${chosen.length}: ${match.entity} "${match.source_display}"`)
      await decideMatchThroughUi(page, match, importId, true)
    }
    return chosen.length
  })

  await phase('remaining pending matches (bulk API) + start diff', async () => {
    const before = await listPendingPage(request, importId)
    log(`remaining pending matches: ${before.total} (after ${uiDecided} decided through the UI)`)
    if (before.total > 0) await bulkDecidePending(request, importId)

    const startButton = page.getByRole('button', { name: 'Start diff' })
    await expect(startButton).toBeVisible({ timeout: 30_000 })

    let diffAccepted = false
    for (let attempt = 1; attempt <= 3 && !diffAccepted; attempt++) {
      const [response] = await Promise.all([
        page.waitForResponse(resp =>
          resp.request().method() === 'POST'
          && new URL(resp.url()).pathname === `/imports/${importId}/diff`),
        startButton.click(),
      ])
      if (response.status() === 202) {
        diffAccepted = true
        break
      }
      const body = await response.json().catch(() => null) as ErrorEnvelope | null
      const details = Array.isArray(body?.error?.details)
        ? body!.error!.details.map(String)
        : [JSON.stringify(body)]
      log(`POST /diff attempt ${attempt} returned ${response.status()}: ${details.join(' | ')}`)
      if (response.status() !== 422) {
        throw new Error(`POST /diff returned ${response.status()}: ${JSON.stringify(body)}`)
      }
      if (attempt === 3) {
        throw new Error(`POST /diff still refused after 3 attempts:\n  - ${details.join('\n  - ')}`)
      }
      await fixDiffBlockers(request, importId, details)
      // Let the refetched matches settle before clicking again.
      await expect(page.getByRole('button', { name: 'Start diff' })).toBeEnabled({ timeout: 30_000 })
    }
    expect(diffAccepted, 'POST /diff accepted').toBe(true)
  })

  // ------------------------------------------------------------------ step 4
  await phase('diff (conflicts review waiting)', async () => {
    await expect(page.locator('[data-step="conflicts"][data-state="waiting"]')).toBeVisible({ timeout: DIFF_TIMEOUT })
    await waitStatus(request, importId, 'awaiting_commit', DIFF_TIMEOUT, 'diff')
  })

  await phase('conflicts review + commit', async () => {
    const { status, data: conflictPage } = await apiJson<ConflictPage>(
      request,
      'GET',
      `/imports/${importId}/conflicts?limit=1`,
    )
    expect(status, 'GET conflicts').toBe(200)
    log(`conflicts: total=${conflictPage.total}, summary=${JSON.stringify(conflictPage.summary)}`)

    if (conflictPage.total > 0) {
      // Summary cards render (the five UPageCards: four counts + blocked).
      for (const text of ['to create', 'to update', 'not imported', 'already invoiced', 'blocked']) {
        await expect(page.getByText(text, { exact: true }).first(), `summary card ${text}`).toBeVisible({ timeout: 30_000 })
      }
    } else {
      await expect(page.getByText('No conflicts', { exact: true }), 'conflicts empty state').toBeVisible({ timeout: 30_000 })
    }

    // The read-only stepper also has a disabled step button named "Commit";
    // the action button renders after it, so `.last()` is the review footer.
    const commitButton = page.getByRole('button', { name: 'Commit', exact: true }).last()
    await expect(commitButton).toBeEnabled({ timeout: 30_000 })
    await commitButton.click()

    const modal = page.getByRole('dialog')
    await expect(modal).toBeVisible()
    await expect(modal).toContainText('Commit this import')

    const [commitResponse] = await Promise.all([
      page.waitForResponse(resp =>
        resp.request().method() === 'POST'
        && new URL(resp.url()).pathname === `/imports/${importId}/commit`),
      modal.getByRole('button', { name: 'Commit', exact: true }).click(),
    ])
    expect(commitResponse.status(), 'POST /commit').toBe(202)
  })

  // ------------------------------------------------------------------ step 5
  const completedJob = await phase('commit (report)', async () => {
    await expect(page.getByText('Import completed', { exact: true })).toBeVisible({ timeout: COMMIT_TIMEOUT })
    return waitStatus(request, importId, 'completed', COMMIT_TIMEOUT, 'commit')
  })

  await phase('final assertions', async () => {
    // Stepper: every one of the 11 steps is done.
    const stepStates = await page.locator('[data-step]').evaluateAll(nodes =>
      nodes.map(node => ({
        step: node.getAttribute('data-step'),
        state: node.getAttribute('data-state'),
      })),
    )
    expect(stepStates.length, 'stepper step count').toBe(11)
    expect(stepStates.filter(item => item.state !== 'done'), 'all stepper steps done').toEqual([])

    // Entity counts through the real API, using the fixture's numbers as lower bounds.
    const expectations: [string, number][] = [
      ['/clients?limit=1', expectedFile.entities.clients],
      ['/candidates?limit=1', expectedFile.entities.candidates],
      ['/placements?limit=1', expectedFile.entities.placements],
      ['/account-managers?limit=1', expectedFile.entities.account_managers],
      ['/subscriptions?limit=1', expectedFile.entities.subscriptions],
    ]
    for (const [path, minimum] of expectations) {
      const { status, data } = await apiJson<{ total: number }>(request, 'GET', path)
      expect(status, `GET ${path}`).toBe(200)
      expect(data.total, `${path} total`).toBeGreaterThanOrEqual(minimum)
    }

    // The import report's created entities match the fixture's created entities.
    const report = completedJob.report
    expect(report, 'import report').toBeTruthy()
    const created = report!.created_entities ?? {}
    expect(created.clients?.length ?? 0, 'report created clients').toBe(expectedFile.entities.clients)
    expect(created.candidates?.length ?? 0, 'report created candidates').toBe(expectedFile.entities.candidates)
    expect(created.account_managers?.length ?? 0, 'report created account managers').toBe(expectedFile.entities.account_managers)
    expect(report!.counts?.committed_records ?? 0, 'report committed records')
      .toBeGreaterThanOrEqual(expectedFile.entities.placements + expectedFile.entities.subscriptions)

    // The report page renders the created entities summary.
    await expect(page.getByText('Created entities', { exact: true })).toBeVisible()
    await expect(page.getByText(`${expectedFile.entities.clients} clients`, { exact: true })).toBeVisible()

    // No uncaught page errors and no failed API responses (except the
    // documented expected billing-dashboard 404 filtered above).
    expect(pageErrors, 'uncaught page errors').toEqual([])
    expect(failedApiResponses, 'unexpected failed API responses').toEqual([])

    log(`timings: ${JSON.stringify(timings)}`)
  })
})
