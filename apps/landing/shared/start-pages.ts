// SPDX-License-Identifier: Apache-2.0

import { startPage } from '#ui/start-page'
import { defaultLocale, type Settings } from './settings'

// The page at an address without a language: /, /imprint and /privacy. It is the start page of the
// UI library, which sends a visitor on to the stored language or to the one of the browser. It is
// written once at build time.
export function startPageFor(settings: Settings, title: string, path = ''): string {
  return startPage({
    locales: [
      { code: 'en-US', name: 'English' },
      { code: 'de-DE', name: 'Deutsch' },
    ],
    defaultLocale,
    title,
    path,
    base: settings.basePath,
    // The site address holds the base path already.
    siteUrl: settings.siteUrl,
    icon: `${settings.basePath}/favicon.svg`,
  })
}
