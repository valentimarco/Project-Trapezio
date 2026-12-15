import { HttpResponse, http } from 'msw'
import type { HttpHandler } from 'msw'
import { saveDb } from '../db'
import type { MockDeps } from '../db'
import type { Settings, SettingsInput } from '~/types'
import { corsHeaders, errorJson, preflight } from './passthrough'

/**
 * The agency settings fakes: `GET` serves `db.settings`, `PUT` replaces
 * it. Nothing else — the send handler is what reads `agency_email`.
 */

export function createSettingsHandlers(deps: MockDeps): HttpHandler[] {
  return [
    http.get('*/settings', ({ request }) => {
      return HttpResponse.json(deps.db().settings, { headers: corsHeaders(request) })
    }),

    http.put('*/settings', async ({ request }) => {
      const db = deps.db()
      const input = await request.json() as SettingsInput
      if (typeof input?.agency_name !== 'string' || typeof input?.agency_email !== 'string' || input.agency_email === '') {
        return errorJson(request, 422, 'validation_failed', 'Invalid settings', [
          ...(typeof input?.agency_name !== 'string' ? [{ field: 'agency_name', rule: 'required', message: 'The agency name is required' }] : []),
          ...(typeof input?.agency_email !== 'string' || input.agency_email === '' ? [{ field: 'agency_email', rule: 'required', message: 'A non-empty agency email is required' }] : []),
        ])
      }
      const settings: Settings = {
        agency_name: input.agency_name,
        agency_email: input.agency_email,
        agency_address: input.agency_address ?? null,
        agency_vat_number: input.agency_vat_number ?? null,
        logo_data_url: input.logo_data_url ?? null,
        updated_at: new Date().toISOString(),
      }
      db.settings = settings
      saveDb(db)
      return HttpResponse.json(settings, { headers: corsHeaders(request) })
    }),

    // ------------------------------------------------------------ preflight
    http.options('*/settings', ({ request }) => preflight(request)),
  ]
}
