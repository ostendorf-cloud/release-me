<!-- SPDX-License-Identifier: Apache-2.0 -->
<script setup lang="ts">
import { product } from '../../shared/settings'
import { ArrowRight, Scale } from '@lucide/vue'

// The comparison with other tools is a table in the documentation. This section says what it
// covers and links to it. The link is built from the address of the documentation, a run-time
// setting.
const { t } = useI18n()
const links = useSiteLinks()
</script>

<template>
  <section id="compare" aria-labelledby="compare-title" class="section-edge relative isolate px-4 py-20 sm:px-6 sm:py-28">
    <div class="section-glow pointer-events-none absolute inset-0 -z-10" aria-hidden="true" />
    <div class="mx-auto max-w-2xl text-center">
      <SectionHeading
        id="compare-title"
        :eyebrow="t('compare.eyebrow')"
        :icon="Scale"
        :title="t('compare.title', { product })"
        :intro="t('compare.text', { product })"
      />
      <div v-for="href in oneOrNone(links.compare)" :key="href" :data-ss-any="href" class="mt-8">
        <UiButton as-child size="lg">
          <a :href="href">{{ t('compare.link') }}<ArrowRight aria-hidden="true" /></a>
        </UiButton>
      </div>
    </div>
  </section>
</template>
