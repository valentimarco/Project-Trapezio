/**
 * The mock switch (design, "Mocks"). With `NUXT_PUBLIC_MOCK_BILLING`
 * off, this plugin returns before touching anything: the dynamic
 * imports below are the only references to `app/mocks`, so none of it
 * ships or executes. With the flag on, the worker is started (and
 * awaited) before any later plugin or page can fetch, and every
 * request the handlers do not cover passes through to the real API
 * (`onUnhandledFrame: 'bypass'` — msw 3's name for the option the
 * design calls `onUnhandledRequest`).
 *
 * The `clients_created` bridge starts once the app is mounted: it
 * listens on the events store, which a later plugin (`events.client`)
 * owns, so subscribing at plugin time would be too early.
 */
export default defineNuxtPlugin({
  name: 'msw',
  enforce: 'pre',
  async setup(nuxtApp) {
    const config = useRuntimeConfig()
    // The build default is the string 'false'; NUXT_PUBLIC_MOCK_BILLING=true
    // arrives parsed as a boolean. One normalization covers both.
    if (String(config.public.mockBilling) !== 'true') return

    const { createMockWorker } = await import('~/mocks/browser')
    try {
      const worker = await createMockWorker(config.public.apiUrl)
      await worker.start({ onUnhandledFrame: 'bypass', quiet: true })
    } catch (error) {
      // No service workers here (insecure context, blocked): run without
      // mocks rather than taking the app down with us.
      console.warn('[gyver] mock worker could not start; running without mocks', error)
      return
    }

    const apiUrl = config.public.apiUrl
    nuxtApp.hook('app:mounted', () => {
      void import('~/mocks/bridge').then(({ startBridge }) => startBridge({ apiUrl }))
    })
  },
})
