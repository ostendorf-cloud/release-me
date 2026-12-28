// SPDX-License-Identifier: Apache-2.0

import homebrew from '../../content/quick-start.txt?raw'
import githubAction from '../../content/workflow.yaml?raw'
import gitlabCi from '../../content/gitlab.yaml?raw'
import container from '../../content/container.txt?raw'
import binary from '../../content/binary.txt?raw'

// How a visitor installs or runs release-me. The choice in the hero and the CI example below it
// follow each other, and the page remembers the choice in this browser. Every snippet is the text of
// the documentation or the README: tests/content.test.ts compares them.
export const installMethods = ['homebrew', 'github-action', 'gitlab-ci', 'container', 'binary'] as const
export type InstallMethod = (typeof installMethods)[number]

export const ciForges = ['github', 'gitlab'] as const
export type CiForge = (typeof ciForges)[number]

export const snippets: Record<InstallMethod, string> = {
  homebrew,
  'github-action': githubAction,
  'gitlab-ci': gitlabCi,
  container,
  binary,
}

export const ciSnippets: Record<CiForge, string> = { github: githubAction, gitlab: gitlabCi }

// The privacy page names this key: tests/legal.test.ts compares them.
export const installStorageKey = 'release_me_install'

function isMethod(value: unknown): value is InstallMethod {
  return installMethods.some((method) => method === value)
}

function isForge(value: unknown): value is CiForge {
  return ciForges.some((forge) => forge === value)
}

export function useInstallChoice() {
  const method = useState<InstallMethod>('install-method', () => 'homebrew')
  const ci = useState<CiForge>('install-ci', () => 'github')
  const restored = useState<boolean>('install-restored', () => false)

  // The prerendered page has the defaults. The stored choice applies once the page is mounted, so
  // the server and the browser render the same first frame.
  onMounted(() => {
    if (restored.value) return
    restored.value = true
    try {
      const stored = JSON.parse(window.localStorage.getItem(installStorageKey) ?? '{}') as Record<string, unknown>
      if (isMethod(stored.method)) method.value = stored.method
      if (isForge(stored.ci)) ci.value = stored.ci
    } catch {
      // Storage can be blocked or hold something else. The defaults stay.
    }
  })

  function save() {
    try {
      window.localStorage.setItem(installStorageKey, JSON.stringify({ method: method.value, ci: ci.value }))
    } catch {
      // Storage can be blocked. The choice then lasts until the page closes.
    }
  }

  // A CI method in the hero sets the CI example, and the CI example sets a CI method in the hero.
  function chooseMethod(value: InstallMethod) {
    method.value = value
    if (value === 'github-action') ci.value = 'github'
    if (value === 'gitlab-ci') ci.value = 'gitlab'
    save()
  }

  function chooseCi(value: CiForge) {
    ci.value = value
    if (method.value === 'github-action' || method.value === 'gitlab-ci') {
      method.value = value === 'github' ? 'github-action' : 'gitlab-ci'
    }
    save()
  }

  return { method, ci, chooseMethod, chooseCi }
}
