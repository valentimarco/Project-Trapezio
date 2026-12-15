import type { Settings } from '~/types'

/**
 * The seeded agency settings — exactly the values Task 6's seed had
 * (the brief pins only `agency_email`; the rest stays empty until the
 * user saves the settings page). `GET`/`PUT /settings` serve and
 * replace this object wholesale.
 */
export const fixtureSettings: Settings = {
  agency_name: 'Gyver Recruiting',
  agency_email: 'fatture@agency.example',
  agency_address: null,
  agency_vat_number: null,
  logo_data_url: null,
  updated_at: null,
}
