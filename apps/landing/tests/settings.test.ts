// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest'
import { docsLink, normalizeUrl, pageUrl, readSettings, variables } from '../shared/settings'

describe('readSettings', () => {
  it('has the public addresses as defaults and no legal links', () => {
    expect(readSettings({})).toEqual({
      siteUrl: 'https://example.com',
      docsUrl: 'https://docs.example.com',
      repositoryUrl: 'https://github.com/ostendorf-cloud/release-me',
      imprintUrl: '',
      privacyUrl: '',
      docsSitemap: '',
      basePath: '',
    })
  })

  it('takes every address from its variable and drops a trailing slash', () => {
    const settings = readSettings({
      [variables.siteUrl]: 'https://example.com/',
      [variables.docsUrl]: 'https://docs.example.com',
      [variables.repositoryUrl]: 'https://git.example.com/org/release-me///',
      [variables.imprintUrl]: 'https://example.com/imprint',
      [variables.privacyUrl]: 'https://example.com/privacy',
    })
    expect(settings).toMatchObject({
      siteUrl: 'https://example.com',
      docsUrl: 'https://docs.example.com',
      repositoryUrl: 'https://git.example.com/org/release-me',
      imprintUrl: 'https://example.com/imprint',
      privacyUrl: 'https://example.com/privacy',
    })
  })

  it('treats an empty variable as unset', () => {
    expect(readSettings({ [variables.docsUrl]: '  ' }).docsUrl).toBe('https://docs.example.com')
    expect(readSettings({ [variables.imprintUrl]: '' }).imprintUrl).toBe('')
  })

  it('refuses a value that is no http address and names the variable', () => {
    expect(() => readSettings({ [variables.docsUrl]: 'docs.example.com' })).toThrow(/DOCS_SITE_URL/)
    expect(() => readSettings({ [variables.repositoryUrl]: 'ftp://example.com' })).toThrow(/http/)
  })
})

describe('normalizeUrl', () => {
  it('refuses a query and a fragment', () => {
    expect(() => normalizeUrl('X', 'https://example.com/?a=1')).toThrow(/query/)
    expect(() => normalizeUrl('X', 'https://example.com/#a')).toThrow(/fragment/)
  })
})

describe('docsLink', () => {
  it('has no link without a documentation address', () => {
    expect(docsLink({ ...readSettings({}), docsUrl: '' }, 'en-US')).toBeNull()
  })

  const settings = readSettings({})

  it('points English to the root of the documentation', () => {
    expect(docsLink(settings, 'en-US', '/getting-started')).toBe('https://docs.example.com/getting-started')
    expect(docsLink(settings, 'en-US')).toBe('https://docs.example.com')
  })

  it('points German below /de-DE', () => {
    expect(docsLink(settings, 'de-DE', '/getting-started')).toBe(
      'https://docs.example.com/de-DE/getting-started',
    )
  })

  it('follows a documentation below a path', () => {
    const below = readSettings({ [variables.docsUrl]: 'https://example.com/docs' })
    expect(docsLink(below, 'en-US', '/getting-started')).toBe('https://example.com/docs/getting-started')
  })
})

describe('pageUrl', () => {
  it('puts the locale into the address of the page', () => {
    expect(pageUrl(readSettings({}), 'de-DE')).toBe('https://example.com/de-DE')
  })
})
