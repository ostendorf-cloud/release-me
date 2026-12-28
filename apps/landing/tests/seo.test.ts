// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest'
import { buildHead, buildLegalHead, robotsTxt, sitemapXml, structuredData } from '../shared/seo'
import { readSettings } from '../shared/settings'
import { startPageFor } from '../shared/start-pages'

const settings = readSettings({})
const input = { settings, locale: 'de-DE', title: 'Titel', description: 'Beschreibung' }

describe('buildHead', () => {
  it('names the canonical address of the locale', () => {
    const { link } = buildHead(input)
    expect(link).toContainEqual({ rel: 'canonical', href: 'https://example.com/de-DE' })
  })

  it('lists every language and a default as alternates', () => {
    const { link } = buildHead(input)
    expect(link.filter((item) => item.rel === 'alternate')).toEqual([
      { rel: 'alternate', hreflang: 'en-US', href: 'https://example.com/en-US' },
      { rel: 'alternate', hreflang: 'de-DE', href: 'https://example.com/de-DE' },
      { rel: 'alternate', hreflang: 'x-default', href: 'https://example.com/en-US' },
    ])
  })

  it('sets the language, the title and the Open Graph tags', () => {
    const head = buildHead(input)
    expect(head.htmlAttrs).toEqual({ lang: 'de-DE' })
    expect(head.title).toBe('Titel')
    expect(head.meta).toContainEqual({ property: 'og:site_name', content: 'Release Me' })
    expect(head.meta).toContainEqual({ name: 'description', content: 'Beschreibung' })
    expect(head.meta).toContainEqual({ property: 'og:locale', content: 'de_DE' })
    expect(head.meta).toContainEqual({ property: 'og:locale:alternate', content: 'en_US' })
    expect(head.meta).toContainEqual({ property: 'og:url', content: 'https://example.com/de-DE' })
  })

  it('adds the picture of the preview only when there is one', () => {
    expect(buildHead(input).meta.some((item) => 'property' in item && item.property === 'og:image')).toBe(
      false,
    )
    const withImage = buildHead({
      ...input,
      image: { url: 'https://example.com/a.webp', width: 1280, height: 800, alt: 'Alt' },
    })
    expect(withImage.meta).toContainEqual({ property: 'og:image', content: 'https://example.com/a.webp' })
    expect(withImage.meta).toContainEqual({ name: 'twitter:card', content: 'summary_large_image' })
  })
})

describe('structured data', () => {
  const image = { url: 'https://example.com/og/og-de-DE.png', width: 1200, height: 630, alt: 'Alt' }

  it('is one data block with the site and the software, with absolute addresses', () => {
    const { script } = buildHead({ ...input, image })
    expect(script).toHaveLength(1)
    expect(script[0]!.type).toBe('application/ld+json')
    const data = JSON.parse(script[0]!.innerHTML)
    expect(data['@context']).toBe('https://schema.org')
    const [site, software] = data['@graph']
    expect(site).toMatchObject({
      '@type': 'WebSite',
      name: 'Release Me',
      url: 'https://example.com/de-DE',
      inLanguage: 'de-DE',
    })
    expect(software).toMatchObject({
      '@type': 'SoftwareApplication',
      name: 'Release Me',
      description: 'Beschreibung',
      url: 'https://example.com/de-DE',
      image: image.url,
    })
  })

  it('has one identifier for each language, so two languages are no one entity with two addresses', () => {
    const ids = (locale: string) =>
      (JSON.parse(structuredData({ ...input, locale }))['@graph'] as { '@id': string; url: string }[]).map(
        (item) => [item['@id'], item.url],
      )
    const [english, german] = [ids('en-US'), ids('de-DE')]
    for (const [index, [id, url]] of english.entries()) {
      expect(id).toContain(url)
      expect(german[index]![0]).not.toBe(id)
    }
  })

  it('names no organization and no rating', () => {
    expect(structuredData(input)).not.toMatch(/Organization|aggregateRating|review/)
  })

  it('follows the base path of the site', () => {
    const below = readSettings({ LANDING_SITE_URL: 'https://example.com/site' })
    expect(structuredData({ ...input, settings: below })).toContain('"url":"https://example.com/site/de-DE"')
  })

  it('cannot end the script element', () => {
    const text = structuredData({ ...input, description: 'a </script><b>' })
    expect(text).not.toContain('<')
    expect(JSON.parse(text)['@graph'][1].description).toBe('a </script><b>')
  })
})

describe('robotsTxt and sitemapXml', () => {
  it('points robots.txt to the sitemap of the site', () => {
    expect(robotsTxt(settings)).toContain('Sitemap: https://example.com/sitemap.xml')
  })

  it('disallows nothing and names the documentation sitemap when set', () => {
    expect(robotsTxt(settings)).not.toContain('Disallow')
    expect(robotsTxt(settings)).not.toContain('docs')
    const shared = readSettings({ DOCS_SITEMAP: 'https://example.com/docs/sitemap_index.xml' })
    const text = robotsTxt(shared)
    expect(text).not.toContain('Disallow')
    expect(text).toContain('Sitemap: https://example.com/docs/sitemap_index.xml\n')
  })

  it('lists each page once with the alternates', () => {
    const xml = sitemapXml(settings)
    const listed = [...xml.matchAll(/<loc>([^<]+)<\/loc>/g)].map((match) => match[1])
    expect(listed).toEqual([
      'https://example.com/en-US',
      'https://example.com/de-DE',
      'https://example.com/en-US/imprint',
      'https://example.com/de-DE/imprint',
      'https://example.com/en-US/privacy',
      'https://example.com/de-DE/privacy',
    ])
    expect(xml).toContain('hreflang="x-default" href="https://example.com/en-US"')
    expect(xml).toContain('hreflang="x-default" href="https://example.com/en-US/privacy"')
  })

  it('follows another address of the site', () => {
    const other = readSettings({ LANDING_SITE_URL: 'https://example.org' })
    expect(sitemapXml(other)).toContain('<loc>https://example.org/en-US</loc>')
  })
})

describe('buildLegalHead', () => {
  const head = buildLegalHead({ ...input, path: '/imprint', title: 'Impressum' })

  it('names its own address and its alternates, not the start page', () => {
    expect(head.link).toEqual([
      { rel: 'canonical', href: 'https://example.com/de-DE/imprint' },
      { rel: 'alternate', hreflang: 'en-US', href: 'https://example.com/en-US/imprint' },
      { rel: 'alternate', hreflang: 'de-DE', href: 'https://example.com/de-DE/imprint' },
      { rel: 'alternate', hreflang: 'x-default', href: 'https://example.com/en-US/imprint' },
    ])
  })

  it('has its own title and may be indexed', () => {
    expect(head.title).toBe('Impressum | Release Me')
    expect(head.meta).toEqual([{ name: 'description', content: 'Beschreibung' }])
  })
})

describe('startPageFor', () => {
  const below = readSettings({ LANDING_SITE_URL: 'https://example.com/site', LANDING_BASE: '/site' })

  it.each(['', '/imprint', '/privacy'] as const)(
    'links both languages below the base path for the path "%s" and is not indexed',
    (path) => {
      const page = startPageFor(below, 'Release Me', path)
      expect(page).toContain(`<a href="/site/en-US${path}" lang="en-US">English</a>`)
      expect(page).toContain(`<a href="/site/de-DE${path}" lang="de-DE">Deutsch</a>`)
      expect(page).toContain(`hreflang="x-default" href="https://example.com/site/en-US${path}"`)
      expect(page).toContain('<link rel="icon" href="/site/favicon.svg">')
      expect(page).toContain('noindex')
    },
  )
})
