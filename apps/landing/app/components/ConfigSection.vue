<!-- SPDX-License-Identifier: Apache-2.0 -->
<script setup lang="ts">
import { commands } from '../commands'
import { ArrowRight, FileCog } from '@lucide/vue'
import config from '../../content/release-me.yaml?raw'

// release-me.yaml of the first release guide, with what its three keys do. The text of the file is
// compared with the guide by tests/content.test.ts.
const { t } = useI18n()
const links = useSiteLinks()
const fileName = 'release-me.yaml'
</script>

<template>
  <section aria-labelledby="config" class="section-edge px-4 py-20 sm:px-6 sm:py-28">
    <div class="mx-auto grid max-w-6xl gap-12 lg:grid-cols-2 lg:items-center lg:gap-16">
      <div>
        <SectionHeading
          id="config"
          align="start"
          :eyebrow="t('config.eyebrow')"
          :icon="FileCog"
          :title="t('config.title')"
          :intro="t('config.intro')"
        />
        <i18n-t keypath="config.commands" scope="global" tag="p" class="mt-4 text-muted-foreground">
          <template #check><code>{{ commands.check }}</code></template>
          <template #next><code>{{ commands.next }}</code></template>
        </i18n-t>
        <div v-for="href in oneOrNone(links.configuration)" :key="href" :data-ss-any="href" class="mt-8">
          <UiButton as-child variant="outline" size="sm">
            <a :href="href">{{ t('config.reference') }}<ArrowRight aria-hidden="true" /></a>
          </UiButton>
        </div>
      </div>
      <CodePanel :code="config" :label="t('config.fileLabel')">
        <template #bar>
          <span class="font-mono text-xs text-muted-foreground">{{ fileName }}</span>
        </template>
      </CodePanel>
    </div>
  </section>
</template>
