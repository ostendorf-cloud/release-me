// SPDX-License-Identifier: Apache-2.0

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { fileURLToPath } from 'node:url'

// The page "Compared with other tools" exists in both languages and holds the same comparison: the
// same tools, the same rows in the same order with the same answers, the same sources and the same
// day of the check. Only the words differ. The notes of the answers are text, so they may differ.
const root = fileURLToPath(new URL('../../../docs/', import.meta.url))
const pages = {
  en: readFileSync(`${root}03.concepts/4.compared-with-other-tools.md`, 'utf8'),
  de: readFileSync(`${root}de/03.concepts/4.compared-with-other-tools.md`, 'utf8'),
}

/** The tables of the page, each as its rows: the answers of a row are `:yes`, `:no`, `:partly` and `:unknown`. */
function tables(markdown: string) {
  const body = markdown.slice(markdown.indexOf('::comparison'), markdown.lastIndexOf('\n::\n'))
  return body
    .split(/\n(?=## )/)
    .slice(1)
    .map((section) => {
      const lines = section.split('\n').filter((line) => line.startsWith('|'))
      const [header, , ...rows] = lines
      return {
        tools: [...header!.matchAll(/\[([^\]]+)\]\(([^)]+)\)/g)].map((match) => match[2]),
        rows: rows.map((row) => {
          const cells = row.split('|').slice(1, -1)
          return cells.slice(1).map((cell) => /:(yes|no|partly|unknown)\b/.exec(cell)?.[1] ?? cell.trim())
        }),
      }
    })
}

test('both languages have the same tables with the same answers', () => {
  const en = tables(pages.en)
  const de = tables(pages.de)
  assert.ok(en.length >= 4, 'the page has the groups of rows')
  assert.deepEqual(de, en)
})

test('every row has an answer for release-me and each of the five other tools', () => {
  for (const table of tables(pages.en)) {
    assert.equal(table.tools.length, 5)
    for (const row of table.rows) assert.equal(row.length, 6)
  }
})

test('a page names the same sources, one list for each tool, and the day of the check', () => {
  const links = (markdown: string) =>
    [...markdown.slice(markdown.lastIndexOf('\n## ')).matchAll(/\]\((https:[^)]+)\)/g)].map((match) => match[1])
  assert.deepEqual(links(pages.de), links(pages.en))
  assert.ok(links(pages.en).length >= 30)
  for (const page of Object.values(pages)) assert.match(page, /2026-12-18/)
})

test('a tool that does not document a feature is marked unknown and no row is left empty', () => {
  for (const table of tables(pages.en)) {
    for (const row of table.rows) for (const cell of row) assert.notEqual(cell, '')
  }
})
