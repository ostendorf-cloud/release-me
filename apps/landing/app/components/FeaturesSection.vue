<!-- SPDX-License-Identifier: Apache-2.0 -->
<script setup lang="ts">
import { commands } from '../commands'
import { product } from '../../shared/settings'
import { ArrowRight, Bot, Boxes, FileText, GitPullRequest, Hash, Server, ShieldCheck, ArrowRightLeft, FlaskConical } from '@lucide/vue'

// What release-me does, one fact for each card. The documentation has the detail. The keys are
// written out, so the check for unused keys sees them.
const { t } = useI18n()
const links = useSiteLinks()
const items = [
  { icon: FileText, title: 'features.changelog.title', text: 'features.changelog.text' },
  { icon: Hash, title: 'features.version.title', text: 'features.version.text' },
  { icon: Boxes, title: 'features.components.title', text: 'features.components.text' },
  { icon: Server, title: 'features.forges.title', text: 'features.forges.text' },
  { icon: FlaskConical, title: 'features.dryRun.title', text: 'features.dryRun.text' },
  { icon: ShieldCheck, title: 'features.signed.title', text: 'features.signed.text' },
  { icon: ArrowRightLeft, title: 'features.migrate.title', text: 'features.migrate.text' },
  { icon: Bot, title: 'features.skills.title', text: 'features.skills.text' },
]
</script>

<template>
  <section aria-labelledby="features" class="section-edge relative isolate px-4 py-20 sm:px-6 sm:py-28">
    <div class="section-glow pointer-events-none absolute inset-0 -z-10" aria-hidden="true" />
    <SectionHeading
      id="features"
      :eyebrow="t('features.eyebrow')"
      :icon="GitPullRequest"
      :title="t('features.title', { product })"
    />
    <ul class="mx-auto mt-14 grid max-w-6xl gap-5 sm:grid-cols-2 lg:grid-cols-4">
      <li v-for="item in items" :key="item.title">
        <UiCard class="h-full gap-4 bg-card/80 shadow-none">
          <UiCardHeader class="gap-4">
            <span class="flex size-10 items-center justify-center rounded-lg bg-primary/10 text-primary">
              <component :is="item.icon" class="size-5" aria-hidden="true" />
            </span>
            <UiCardTitle class="text-lg leading-snug">{{ t(item.title) }}</UiCardTitle>
          </UiCardHeader>
          <UiCardContent class="text-muted-foreground">
            <i18n-t v-if="item.text === 'features.migrate.text'" keypath="features.migrate.text" scope="global">
              <template #migrate><code>{{ commands.migrate }}</code></template>
            </i18n-t>
            <template v-else>{{ t(item.text, { product }) }}</template>
          </UiCardContent>
        </UiCard>
      </li>
    </ul>
    <div v-for="href in oneOrNone(links.verify)" :key="href" :data-ss-any="href" class="mt-10 text-center">
      <UiButton as-child variant="outline" size="sm">
        <a :href="href">{{ t('features.link') }}<ArrowRight aria-hidden="true" /></a>
      </UiButton>
    </div>
  </section>
</template>
