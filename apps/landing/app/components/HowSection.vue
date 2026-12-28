<!-- SPDX-License-Identifier: Apache-2.0 -->
<script setup lang="ts">
import { commands } from '../commands'
import { product } from '../../shared/settings'
import { Route } from '@lucide/vue'

// The four steps from the commit history to a release.
const { t } = useI18n()
const steps = [
  { title: 'how.step1.title', text: 'how.step1.text' },
  { title: 'how.step2.title', text: 'how.step2.text' },
  { title: 'how.step3.title', text: 'how.step3.text' },
  { title: 'how.step4.title', text: 'how.step4.text' },
]
</script>

<template>
  <section aria-labelledby="how" class="section-edge relative isolate px-4 py-20 sm:px-6 sm:py-28">
    <div class="section-glow pointer-events-none absolute inset-0 -z-10" aria-hidden="true" />
    <SectionHeading
      id="how"
      :eyebrow="t('how.eyebrow')"
      :icon="Route"
      :title="t('how.title')"
    >
      <i18n-t keypath="how.intro" scope="global">
        <template #run><code>{{ commands.run }}</code></template>
      </i18n-t>
    </SectionHeading>
    <ol class="mx-auto mt-14 grid max-w-6xl gap-5 sm:grid-cols-2 lg:grid-cols-4">
      <li v-for="(step, index) in steps" :key="step.title">
        <div class="flex h-full flex-col gap-3 rounded-xl border bg-card/80 p-6">
          <span
            class="flex size-9 items-center justify-center rounded-full bg-primary text-sm font-semibold text-primary-foreground tabular-nums"
            aria-hidden="true"
          >
            {{ index + 1 }}
          </span>
          <h3 class="text-lg leading-snug font-semibold">{{ t(step.title) }}</h3>
          <p class="text-muted-foreground">{{ t(step.text, { product }) }}</p>
        </div>
      </li>
    </ol>
  </section>
</template>
