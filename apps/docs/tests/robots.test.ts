// SPDX-License-Identifier: Apache-2.0

import assert from 'node:assert/strict'
import { existsSync, readFileSync } from 'node:fs'
import { test } from 'node:test'
import { fileURLToPath } from 'node:url'
import { siteUrl } from '../site.ts'

// The build writes robots.txt from server/routes/robots.txt.ts. This test reads the file of the
// build, so `task build:docs` runs before it. The address is the one of the site settings: the
// default of a plain build, or the placeholders of the image build, which carry the base path once.
const file = fileURLToPath(new URL('../.output/public/robots.txt', import.meta.url))

test('the generated robots.txt allows everything and names the sitemap once, with the base path', () => {
  assert.ok(existsSync(file), 'no robots.txt in the build: run task build:docs first')
  const lines = readFileSync(file, 'utf8').split('\n')
  assert.deepEqual(lines, [
    'User-agent: *',
    'Allow: /',
    '',
    `Sitemap: ${siteUrl}/sitemap_index.xml`,
    '',
  ])
})
