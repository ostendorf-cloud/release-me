// SPDX-License-Identifier: Apache-2.0

import { siteUrl } from './site'

// The base path of the site, without a trailing slash. The theme writes the address of the logo as
// it finds it, so the address carries the base path. The image build sets a placeholder for it,
// which the file server replaces when it starts.
const basePath = (process.env.NUXT_APP_BASE_URL ?? '').replace(/\/+$/, '')

// The documentation site of release-me. It extends the duxt layer and reads its pages from the
// docs folder at the root of the repository.
export default defineNuxtConfig({
  appConfig: {
    duxt: {
      logo: { src: `${basePath}/wordmark.svg`, srcDark: `${basePath}/wordmark-dark.svg` },
      // The legal pages are hosted by the operator. An empty address shows no link.
      legal: { imprint: process.env.IMPRINT_URL ?? '', privacyPolicy: process.env.PRIVACY_URL ?? '' },
    },
  },

  compatibilityDate: '2026-12-01',
  extends: ['@kirchdev/duxt'],
  modules: ['@nuxt/eslint'],
  devtools: { enabled: false },
  telemetry: false,

  // The preview picture of a page is 1200 by 630 pixels, the size that link previews ask for.
  ogImage: { defaults: { width: 1200, height: 630 } },

  // The brand tokens, loaded after the layer.
  css: ['~/assets/css/main.css'],

  devServer: {
    host: '127.0.0.1',
    port: 3100,
  },

  // The robots module refuses to write a robots.txt when the site has a base path, and logs an
  // error for it. It is switched off for the file, because the route below writes the file itself
  // at build time. The meta tags of the module stay.
  robots: { robotsTxt: false },

  // The robots module answers /robots.txt at run time only. The image has no server, so the build
  // writes the file (server/routes/robots.txt.ts). It names the sitemap of the site.
  nitro: { prerender: { routes: ['/robots.txt'] } },

  // The origin of the site: canonical links, hreflang, the sitemap and llms.txt need it.
  i18n: {
    defaultLocale: 'en-US',
    baseUrl: siteUrl,
    // No cookie: the path carries the language, and the root address leads to a fixed page.
    detectBrowserLanguage: false,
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
