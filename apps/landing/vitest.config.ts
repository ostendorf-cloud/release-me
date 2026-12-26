// SPDX-License-Identifier: Apache-2.0

import { fileURLToPath } from 'node:url'
import { defineConfig } from 'vitest/config'

export default defineConfig({
  resolve: {
    // The alias of the UI library, for the code that imports it by this path. Nuxt sets it in a build.
    alias: { '#ui': fileURLToPath(new URL('./node_modules/@ostendorf-cloud/ui/app', import.meta.url)) },
  },
  test: {
    environment: 'node',
    include: ['tests/**/*.test.ts'],
  },
})
