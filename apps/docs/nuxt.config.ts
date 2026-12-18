import { siteUrl } from './site'

// The documentation site of release-me. It extends the duxt layer and reads its pages from the
// docs folder at the root of the repository.
export default defineNuxtConfig({
  appConfig: {
    duxt: { logo: { src: '/wordmark.svg', srcDark: '/wordmark-dark.svg' } },
  },

  compatibilityDate: '2026-12-01',
  extends: ['@kirchdev/duxt'],
  modules: ['@nuxt/eslint'],
  devtools: { enabled: false },
  telemetry: false,

  // The brand tokens, loaded after the layer.
  css: ['~/assets/css/main.css'],

  devServer: {
    host: '127.0.0.1',
    port: 3100,
  },

  // The robots module answers /robots.txt at run time only. The export has no server, so the
  // build writes the file. It names the sitemap of the site.
  nitro: { prerender: { routes: ['/robots.txt'] } },

  // The origin of the site: canonical links, hreflang, the sitemap and llms.txt need it.
  i18n: {
    defaultLocale: 'en-US',
    baseUrl: siteUrl,
    detectBrowserLanguage: { fallbackLocale: 'en-US' },
  },

  // Icons come from the bundle of the site, never from the Iconify API. The layer names the
  // icons of its own components, and this one is chosen at run time by the language menu.
  icon: {
    fallbackToApi: false,
    provider: { server: 'server', client: 'none' },
    clientBundle: { icons: ['lucide:globe'] },
  },

  app: {
    head: {
      link: [{ rel: 'icon', type: 'image/svg+xml', href: '/favicon.svg' }],
    },
  },
})
