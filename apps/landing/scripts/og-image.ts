// SPDX-License-Identifier: Apache-2.0

// `task landing:og-images`: makes the picture for link previews, one for each language.
//
// A link preview wants a picture of 1200 by 630 pixels from the own origin. The picture shows the
// mark, the name, the headline of the page and the commands of the quick start, drawn as SVG and
// saved as PNG. The texts come from the message files and the content folder, so the picture says
// what the page says. The files are committed: a build needs no font. Run it again after the
// headline, the commands or the mark changed.
import { mkdir, readFile } from 'node:fs/promises'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import sharp from 'sharp'
import { locales, product } from '../shared/settings.ts'
import { ogHeight, ogName, ogWidth } from '../shared/og.ts'

const outDir = fileURLToPath(new URL('../public/og', import.meta.url))
const localeDir = fileURLToPath(new URL('../i18n/locales', import.meta.url))
const commandsFile = fileURLToPath(new URL('../content/quick-start.txt', import.meta.url))

// The colors of the light theme of the page, as hex values of the tokens in landing.css. This script
// is the only place besides the token file.
const background = '#fcfcfe'
const foreground = '#16151f'
const accent = '#6741ca'
const muted = '#5d5c68'
const panel = '#f3f3f9'
const glowAccent = '#e0d7ff'
const glowBlue = '#cfedff'

// The mark of the site, the same path as public/favicon.svg.
const markPath =
  'M3.5 6A2.5 2.5 0 0 1 6 3.5h7.6a2.5 2.5 0 0 1 1.77.73l5.4 5.4a3 3 0 0 1 0 4.24l-5.4 5.4a2.5 2.5 0 0 1-1.77.73H6A2.5 2.5 0 0 1 3.5 18Zm5.5 3.2L5.6 12.9h2.2V16h2.4v-3.1h2.2Z'

const escape = (text: string) => text.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')

/** Breaks a text into lines of at most `width` characters, at spaces. */
export function wrap(text: string, width: number): string[] {
  const out: string[] = []
  let line = ''
  for (const word of text.split(' ')) {
    if (line !== '' && `${line} ${word}`.length > width) {
      out.push(line)
      line = word
    } else {
      line = line === '' ? word : `${line} ${word}`
    }
  }
  if (line !== '') out.push(line)
  return out
}

function svg(title: string, commands: string[]): string {
  const titleLines = wrap(title, 28)
    .map((text, i) => `<text x="72" y="${210 + i * 68}" font-size="58" font-weight="700" letter-spacing="-1" fill="${foreground}">${escape(text)}</text>`)
    .join('')
  const code = commands
    .map((text, i) => `<text x="104" y="${462 + i * 38}" font-family="Menlo, Consolas, monospace" font-size="24" fill="${foreground}">${escape(text)}</text>`)
    .join('')
  return `<svg xmlns="http://www.w3.org/2000/svg" width="${ogWidth}" height="${ogHeight}" viewBox="0 0 ${ogWidth} ${ogHeight}" font-family="-apple-system, 'Segoe UI', Helvetica, Arial, sans-serif">
<defs>
<radialGradient id="a" cx="50%" cy="0%" r="70%"><stop offset="0" stop-color="${glowAccent}"/><stop offset="1" stop-color="${glowAccent}" stop-opacity="0"/></radialGradient>
<radialGradient id="b" cx="100%" cy="20%" r="50%"><stop offset="0" stop-color="${glowBlue}"/><stop offset="1" stop-color="${glowBlue}" stop-opacity="0"/></radialGradient>
</defs>
<rect width="${ogWidth}" height="${ogHeight}" fill="${background}"/>
<rect width="${ogWidth}" height="${ogHeight}" fill="url(#a)"/>
<rect width="${ogWidth}" height="${ogHeight}" fill="url(#b)"/>
<g fill="${accent}" transform="translate(72 52) scale(2.5)"><path fill-rule="evenodd" d="${markPath}"/></g>
<text x="148" y="98" font-size="34" font-weight="700" fill="${accent}">${escape(product)}</text>
${titleLines}
<rect x="72" y="408" width="1056" height="166" rx="16" fill="${panel}"/>
${code}
<text x="1128" y="70" text-anchor="end" font-size="24" fill="${muted}">Apache-2.0</text>
</svg>`
}

await mkdir(outDir, { recursive: true })
const commands = (await readFile(commandsFile, 'utf8')).trimEnd().split('\n')
for (const locale of locales) {
  const messages = JSON.parse(await readFile(join(localeDir, `${locale}.json`), 'utf8')) as {
    hero: { title: string }
  }
  const target = join(outDir, ogName(locale))
  await sharp(Buffer.from(svg(messages.hero.title, commands))).png({ compressionLevel: 9 }).toFile(target)
  console.log(`og-image: ${locale} -> ${target}`)
}
