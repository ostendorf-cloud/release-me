// SPDX-License-Identifier: Apache-2.0

import { readFileSync, readdirSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

// The file server removes the element of an empty address from the prerendered page. A v-if on such a
// link expects a comment in its place, so hydration fails. Components render these links with v-for.
const components = fileURLToPath(new URL('../app/components', import.meta.url))

describe('a link whose address can be empty', () => {
  it.each(readdirSync(components).filter((name) => name.endsWith('.vue')))('has no v-if in %s', (name) => {
    expect(readFileSync(`${components}/${name}`, 'utf8')).not.toMatch(/v-(if|else-if|show)="[^"]*\blinks\./)
  })
})
