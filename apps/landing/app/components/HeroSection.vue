<!-- SPDX-License-Identifier: Apache-2.0 -->
<script setup lang="ts">
import { product } from '../../shared/settings'
import { ArrowRight, Scale } from '@lucide/vue'

// The headline, what release-me does in two sentences, the two buttons, the install switch and
// three facts about the tool. The background is HeroBackdrop.
const { t } = useI18n()
const links = useSiteLinks()
const facts = [
  { value: 'hero.facts.forges.value', label: 'hero.facts.forges.label' },
  { value: 'hero.facts.binary.value', label: 'hero.facts.binary.label' },
  { value: 'hero.facts.license.value', label: 'hero.facts.license.label' },
]
</script>

<template>
  <section class="relative isolate overflow-hidden px-4 pt-16 pb-20 sm:px-6 sm:pt-24 sm:pb-28">
    <HeroBackdrop />
    <div class="mx-auto max-w-3xl text-center">
      <h1 class="text-4xl font-semibold tracking-tighter text-balance sm:text-6xl">{{ t('hero.title') }}</h1>
      <p class="mx-auto mt-6 max-w-2xl text-lg text-muted-foreground text-pretty sm:text-xl">
        {{ t('hero.lead', { product }) }}
      </p>
      <div class="mt-9 flex flex-wrap items-center justify-center gap-3">
        <UiButton v-for="href in oneOrNone(links.start)" :key="href" as-child size="lg">
          <a :href="href">{{ t('hero.start') }}<ArrowRight aria-hidden="true" /></a>
        </UiButton>
        <UiButton v-for="href in oneOrNone(links.compare)" :key="href" as-child size="lg" variant="outline">
          <a :href="href" :data-ss-any="href"><Scale aria-hidden="true" />{{ t('hero.compare') }}</a>
        </UiButton>
      </div>
    </div>
    <div class="mx-auto mt-12 max-w-3xl">
      <InstallSwitch />
    </div>
    <ul class="mx-auto mt-12 grid max-w-3xl grid-cols-1 gap-6 text-center sm:grid-cols-3">
      <li v-for="fact in facts" :key="fact.value">
        <p class="text-2xl font-semibold tracking-tight">{{ t(fact.value) }}</p>
        <p class="mt-1 text-sm text-muted-foreground">{{ t(fact.label) }}</p>
      </li>
    </ul>
  </section>
</template>
