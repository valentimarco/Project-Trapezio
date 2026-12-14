// https://nuxt.com/docs/api/configuration/nuxt-config
export default defineNuxtConfig({
  compatibilityDate: '2025-07-15',
  devtools: { enabled: true },

  // SPA: no server rendering, the server only ships the app shell.
  ssr: false,

  // Components resolve by file name (PageHeader, ConfirmModal, …), the
  // shell subfolder does not become a name prefix.
  components: [{ path: '~/components', pathPrefix: false }],

  modules: ['@nuxt/ui', '@pinia/nuxt', '@pinia/colada-nuxt'],

  css: ['~/assets/css/main.css'],

  nitro: { preset: 'bun' },

  runtimeConfig: {
    public: {
      apiUrl: 'http://localhost:8080',
      mockBilling: 'false',
      posthogKey: '',
      posthogHost: 'https://eu.i.posthog.com',
    },
  },
})
