// SPDX-License-Identifier: Apache-2.0

import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'

const read = (path: string) => readFileSync(new URL(path, import.meta.url), 'utf8')

/** The lines of the first fenced block of a language in a Markdown text that hold the given text. */
function fencedBlocks(markdown: string, language: string): string[] {
  const blocks: string[] = []
  const lines = markdown.split('\n')
  let current: string[] | null = null
  for (const line of lines) {
    const fence = /^\s*```(\w*)\s*$/.exec(line)
    if (fence && current === null && fence[1] === language) {
      current = []
    } else if (fence && current !== null) {
      // Remove the indent of the block, so a block inside a list compares with a plain file.
      const indent = Math.min(...current.filter((text) => text.trim() !== '').map((text) => /^ */.exec(text)![0].length))
      blocks.push(current.map((text) => text.slice(indent)).join('\n') + '\n')
      current = null
    } else if (current !== null) {
      current.push(line)
    }
  }
  return blocks
}

// The install switch, the configuration and the CI example show snippets. None of them is typed for
// the page: each is the text of the README or of the documentation, in both languages.
describe('the content of the page', () => {
  for (const [language, base] of [
    ['English', '../../../docs'],
    ['German', '../../../docs/de'],
  ] as const) {
    it(`shows the GitLab include of the GitLab guide, unchanged (${language})`, () => {
      const guide = read(`${base}/02.guides/2.release-with-gitlab.md`)
      expect(fencedBlocks(guide, 'yaml')).toContain(read('../content/gitlab.yaml'))
    })

    it(`shows the container command of the install page, unchanged (${language})`, () => {
      const page = read(`${base}/01.getting-started/2.install.md`)
      expect(fencedBlocks(page, 'sh')).toContain(read('../content/container.txt'))
    })

    it(`shows the binary download of the install page, unchanged (${language})`, () => {
      const page = read(`${base}/01.getting-started/2.install.md`)
      expect(fencedBlocks(page, 'sh')).toContain(read('../content/binary.txt'))
    })

    it(`shows the Homebrew command of the install page (${language})`, () => {
      const page = read(`${base}/01.getting-started/2.install.md`)
      expect(fencedBlocks(page, 'sh')).toContain(read('../content/quick-start.txt').split('\n')[0] + '\n')
    })
  }

  it('shows the configuration of the first release guide, unchanged', () => {
    const guide = read('../../../docs/01.getting-started/3.first-release.md')
    expect(fencedBlocks(guide, 'yaml')).toContain(read('../content/release-me.yaml'))
  })

  it('shows the commands of the quick start of the README, unchanged', () => {
    const commands = read('../content/quick-start.txt').trimEnd().split('\n')
    const readme = read('../../../README.md')
    expect(fencedBlocks(readme, 'sh')[0]).toBe(read('../content/quick-start.txt'))
    expect(commands).toHaveLength(3)
  })

  it('shows the job of the GitHub Actions guide, unchanged', () => {
    const guide = read('../../../docs/02.guides/1.release-with-github-actions.md')
    expect(fencedBlocks(guide, 'yaml')).toContain(read('../content/workflow.yaml'))
  })

  it('names the license of the repository', () => {
    expect(read('../../../LICENSE')).toContain('Apache License')
    expect(read('../i18n/locales/en-US.json')).toContain('Apache-2.0')
  })
})
