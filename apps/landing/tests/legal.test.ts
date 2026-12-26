// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest'
import { installStorageKey } from '../app/composables/useInstallChoice'
import { storageParagraphs } from '../app/legal/storage'
import { locales } from '../shared/settings'

// The keys a paragraph names, in the quotation marks of its language.
const keys = (text: string) => [...text.matchAll(/["„]([a-z][a-z0-9_:-]*)["“]/g)].map((match) => match[1])

describe('the text about storage of this site', () => {
  it('has the same paragraphs in both languages, each naming the same keys', () => {
    expect(storageParagraphs['de-DE']).toHaveLength(storageParagraphs['en-US'].length)
    for (const [index, german] of storageParagraphs['de-DE'].entries()) {
      expect(keys(german)).not.toHaveLength(0)
      expect(keys(german)).toEqual(keys(storageParagraphs['en-US'][index]!))
    }
  })

  it.each(locales)('names the key of the install choice in %s', (locale) => {
    expect(storageParagraphs[locale].flatMap(keys)).toContain(installStorageKey)
  })
})
