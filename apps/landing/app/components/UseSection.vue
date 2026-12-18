<!-- SPDX-License-Identifier: Apache-2.0 -->
<script setup lang="ts">
import { ArrowRight, Rocket } from '@lucide/vue'
import workflow from '../../content/workflow.yaml?raw'

// The job for GitHub Actions, the way the guide shows it, with the other ways to run release-me
// as links to the documentation.
const { t } = useI18n()
const links = useSiteLinks()
</script>

<template>
  <section aria-labelledby="use" class="border-t px-4 py-20 sm:px-6 sm:py-28">
    <div class="mx-auto grid max-w-6xl gap-12 lg:grid-cols-2 lg:items-center lg:gap-16">
      <div>
        <SectionHeading
          id="use"
          align="start"
          :eyebrow="t('use.eyebrow')"
          :icon="Rocket"
          :title="t('use.title')"
          :intro="t('use.intro')"
        />
        <ul class="mt-8 flex flex-wrap gap-3">
          <li v-if="links.github" :data-ss-any="links.github">
            <UiButton as-child variant="outline" size="sm">
              <a :href="links.github">{{ t('use.github') }}<ArrowRight aria-hidden="true" /></a>
            </UiButton>
          </li>
          <li v-if="links.gitlab" :data-ss-any="links.gitlab">
            <UiButton as-child variant="outline" size="sm">
              <a :href="links.gitlab">{{ t('use.gitlab') }}<ArrowRight aria-hidden="true" /></a>
            </UiButton>
          </li>
          <li v-if="links.install" :data-ss-any="links.install">
            <UiButton as-child variant="outline" size="sm">
              <a :href="links.install">{{ t('use.install') }}<ArrowRight aria-hidden="true" /></a>
            </UiButton>
          </li>
          <li v-if="links.migrate" :data-ss-any="links.migrate">
            <UiButton as-child variant="outline" size="sm">
              <a :href="links.migrate">{{ t('use.migrate') }}<ArrowRight aria-hidden="true" /></a>
            </UiButton>
          </li>
        </ul>
      </div>
      <WindowFrame :title="t('use.windowTitle')">
        <pre
          class="p-4 font-mono text-xs leading-relaxed whitespace-pre-wrap [overflow-wrap:anywhere] sm:p-6 sm:text-sm"
          tabindex="0"
          :aria-label="t('use.windowTitle')"
        >{{ workflow }}</pre>
      </WindowFrame>
    </div>
  </section>
</template>
