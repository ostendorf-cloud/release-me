<!-- SPDX-License-Identifier: Apache-2.0 -->
<script setup lang="ts">
import { ArrowRight, Rocket } from '@lucide/vue'
import { ciForges, ciSnippets, useInstallChoice, type CiForge } from '../composables/useInstallChoice'

// The release job for GitHub Actions or GitLab CI, as the two guides show it. The switch follows the
// install control in the hero and changes it when it points at a CI method.
const { t } = useI18n()
const links = useSiteLinks()
const { ci, chooseCi } = useInstallChoice()

const names: Record<CiForge, string> = { github: 'ci.github', gitlab: 'ci.gitlab' }
const note = computed(() => (ci.value === 'github' ? t('ci.githubNote') : t('ci.gitlabNote')))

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
          :intro="t('ci.intro')"
        />
        <p class="mt-4 text-muted-foreground">{{ note }}</p>
        <div class="mt-8 flex flex-wrap gap-3">
          <UiButton v-if="ci === 'github' && links.github" as-child variant="outline" size="sm">
            <a :href="links.github" :data-ss-any="links.github">{{ t('ci.githubGuide') }}<ArrowRight aria-hidden="true" /></a>
          </UiButton>
          <UiButton v-if="ci === 'gitlab' && links.gitlab" as-child variant="outline" size="sm">
            <a :href="links.gitlab" :data-ss-any="links.gitlab">{{ t('ci.gitlabGuide') }}<ArrowRight aria-hidden="true" /></a>
          </UiButton>
          <UiButton v-if="links.migrate" as-child variant="ghost" size="sm">
            <a :href="links.migrate" :data-ss-any="links.migrate">{{ t('ci.migrate') }}<ArrowRight aria-hidden="true" /></a>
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
