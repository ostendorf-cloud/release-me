// SPDX-License-Identifier: Apache-2.0

import { docsLink, type Settings } from '../../shared/settings'

// The settings of the build: shared/settings.ts. They are written into every page. The file server
// writes the real addresses into the page when it starts, so the page a browser or a crawler gets
// is complete and the page the browser renders agrees with it.
export function useSiteSettings(): Settings {
  return useRuntimeConfig().public as unknown as Settings
}

// A link is null when its address is not set. The component then renders nothing: the file server
// leaves no element in the HTML for it either.
export function useSiteLinks() {
  const settings = useSiteSettings()
  const { locale } = useI18n()
  return computed(() => {
    const repository = settings.repositoryUrl || null
    return {
      docs: docsLink(settings, locale.value),
      start: docsLink(settings, locale.value, '/getting-started/first-release'),
      install: docsLink(settings, locale.value, '/getting-started/install'),
      github: docsLink(settings, locale.value, '/guides/release-with-github-actions'),
      gitlab: docsLink(settings, locale.value, '/guides/release-with-gitlab'),
      migrate: docsLink(settings, locale.value, '/guides/migrate-from-release-please'),
      verify: docsLink(settings, locale.value, '/guides/verify-a-release'),
      configuration: docsLink(settings, locale.value, '/reference/configuration'),
      compare: docsLink(settings, locale.value, '/concepts/compared-with-other-tools'),
      repository,
      license: repository ? `${repository}/blob/main/LICENSE` : null,
      security: repository ? `${repository}/security` : null,
      // The legal pages have no default: no address, no link.
      imprint: settings.imprintUrl || null,
      privacy: settings.privacyUrl || null,
    }
  })
}

// A link as a list of one or no address, for v-for. A component renders a link this way and not with
// v-if: the file server removes the element of an empty address from the prerendered page, and Vue
// expects a comment where a v-if renders nothing, so hydration would fail.
export function oneOrNone(address: string | null): string[] {
  return address ? [address] : []
}
