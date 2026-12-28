<!-- SPDX-License-Identifier: Apache-2.0 -->
<script setup lang="ts">
import { commands } from '../commands'
import { product } from '../../shared/settings'
import { ArrowRight, Rocket } from '@lucide/vue'
import { ciForges, ciSnippets, useInstallChoice, type CiForge } from '../composables/useInstallChoice'

// The release job for GitHub Actions or GitLab CI, as the two guides show it. The switch follows the
// install control in the hero and changes it when it points at a CI method.
const { t } = useI18n()
const links = useSiteLinks()
const { ci, chooseCi } = useInstallChoice()

const names: Record<CiForge, string> = { github: 'ci.github', gitlab: 'ci.gitlab' }
const note = computed(() => (ci.value === 'github' ? t('ci.githubNote', { product }) : t('ci.gitlabNote')))

function onChange(value: unknown) {
  const next = ciForges.find((item) => item === value)
  if (next) chooseCi(next)
}
</script>

<template>
  <section aria-labelledby="ci" class="section-edge relative isolate px-4 py-20 sm:px-6 sm:py-28">
    <div class="section-glow pointer-events-none absolute inset-0 -z-10" aria-hidden="true" />
    <div class="mx-auto grid max-w-6xl gap-12 lg:grid-cols-2 lg:items-center lg:gap-16">
      <div>
        <SectionHeading
          id="ci"
          align="start"
          :eyebrow="t('ci.eyebrow')"
          :icon="Rocket"
          :title="t('ci.title')"
        >
          <i18n-t keypath="ci.intro" scope="global">
            <template #run><code>{{ commands.run }}</code></template>
          </i18n-t>
        </SectionHeading>
        <p class="mt-4 text-muted-foreground">{{ note }}</p>
        <div class="mt-8 flex flex-wrap gap-3">
          <UiButton v-for="href in oneOrNone(ci === 'github' ? links.github : null)" :key="href" as-child variant="outline" size="sm">
            <a :href="href" :data-ss-any="href">{{ t('ci.githubGuide') }}<ArrowRight aria-hidden="true" /></a>
          </UiButton>
          <UiButton v-for="href in oneOrNone(ci === 'gitlab' ? links.gitlab : null)" :key="href" as-child variant="outline" size="sm">
            <a :href="href" :data-ss-any="href">{{ t('ci.gitlabGuide') }}<ArrowRight aria-hidden="true" /></a>
          </UiButton>
          <UiButton v-for="href in oneOrNone(links.migrate)" :key="href" as-child variant="ghost" size="sm">
            <a :href="href" :data-ss-any="href">{{ t('ci.migrate') }}<ArrowRight aria-hidden="true" /></a>
          </UiButton>
        </div>
      </div>
      <CodePanel :code="ciSnippets[ci]" :label="t('ci.snippet', { forge: t(names[ci]) })">
        <template #bar>
          <UiTabs :model-value="ci" @update:model-value="onChange">
            <UiTabsList :aria-label="t('ci.label')">
              <UiTabsTrigger v-for="item in ciForges" :key="item" :value="item">{{ t(names[item]) }}</UiTabsTrigger>
            </UiTabsList>
          </UiTabs>
        </template>
      </CodePanel>
    </div>
  </section>
</template>
