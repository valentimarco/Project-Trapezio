import type { PostHog, PostHogConfig } from 'posthog-js'

// The active PostHog client, once initialized. Module-level so
// `tracingHeaders()` works from anywhere (and returns `{}` when
// PostHog is disabled or the plugin has not run yet).
let active: PostHog | null = null

/**
 * Headers that tie server-side requests to the PostHog session.
 * `{}` when PostHog is disabled (no key) or no session exists yet.
 */
export function tracingHeaders(): Record<string, string> {
  const distinctId = active?.get_distinct_id()
  const sessionId = active?.get_session_id()
  if (!distinctId || !sessionId) return {}
  return {
    'X-PostHog-Distinct-Id': distinctId,
    'X-PostHog-Session-Id': sessionId,
  }
}

export default defineNuxtPlugin(async () => {
  const config = useRuntimeConfig()
  const key = config.posthogKey
  let posthog: PostHog | null = null

  // No key: stay inert, never load posthog-js.
  if (key) {
    const { default: client } = await import('posthog-js')
    client.init(key, {
      api_host: config.public.posthogHost,
      session_recording: { maskAllInputs: true },
    } satisfies PostHogConfig)
    active = client
    posthog = client
  }

  return { provide: { posthog } }
})
