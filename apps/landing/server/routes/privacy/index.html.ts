// SPDX-License-Identifier: Apache-2.0

import type { Settings } from '../../../shared/settings'
import { startPageFor } from '../../../shared/start-pages'

// Written once at build time: the prerender renders this route into privacy/index.html. No server runs.
export default defineEventHandler((event) => {
  setHeader(event, 'Content-Type', 'text/html; charset=utf-8')
  const settings = useRuntimeConfig(event).public as unknown as Settings
  return startPageFor(settings, 'Privacy / Datenschutz', '/privacy')
})
