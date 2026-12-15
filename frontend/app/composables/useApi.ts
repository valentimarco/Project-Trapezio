import createClient, { type Client } from 'openapi-fetch'
import type { Api, Billing } from '~/types'
import { tracingHeaders } from '~/plugins/posthog.client'
import { ApiError, toUiError } from '~/utils/apiError'

/** What every openapi-fetch call resolves to: data on 2xx, parsed body otherwise. */
type FetchResult<T> = { data?: T; error?: unknown; response: Response }

/**
 * The two typed API clients (same backend, two OpenAPI specs) plus `unwrap`,
 * which turns openapi-fetch's `{ data, error, response }` result into plain
 * data and throws `ApiError` for any non-2xx response or network failure.
 */
export function useApi(): {
  api: Client<Api>
  billing: Client<Billing>
  unwrap: <T>(p: Promise<FetchResult<T>>) => Promise<T>
} {
  const config = useRuntimeConfig()
  const baseUrl = config.public.apiUrl

  const api = createClient<Api>({ baseUrl })
  const billing = createClient<Billing>({ baseUrl })

  api.use({
    onRequest({ request }) {
      for (const [name, value] of Object.entries(tracingHeaders())) {
        request.headers.set(name, value)
      }
    },
  })
  billing.use({
    onRequest({ request }) {
      for (const [name, value] of Object.entries(tracingHeaders())) {
        request.headers.set(name, value)
      }
    },
  })

  async function unwrap<T>(p: Promise<FetchResult<T>>): Promise<T> {
    let result: FetchResult<T>
    try {
      result = await p
    } catch {
      // fetch itself failed: offline, DNS, connection refused.
      throw new ApiError(0, toUiError(0, undefined))
    }
    if (!result.response.ok) {
      throw new ApiError(result.response.status, toUiError(result.response.status, result.error))
    }
    return result.data as T
  }

  return { api, billing, unwrap }
}
