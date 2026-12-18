<!-- SPDX-License-Identifier: Apache-2.0 -->
<script setup lang="ts">
import config from '../../content/release-me.yaml?raw'
import commands from '../../content/quick-start.txt?raw'

// The picture of the product: a small release-me.yaml and the commands that check it and print the
// next version. Both come from files that tests/content.test.ts compares with the README and the
// documentation, so nothing on the page is invented.
const { t } = useI18n()
</script>

<template>
  <WindowFrame :title="t('hero.windowTitle')">
    <div class="grid divide-y lg:grid-cols-2 lg:divide-x lg:divide-y-0">
      <figure class="min-w-0">
        <figcaption class="border-b px-4 py-2 font-mono text-xs text-muted-foreground">
          {{ t('hero.configTitle') }}
        </figcaption>
        <pre
          class="p-4 font-mono text-xs leading-relaxed whitespace-pre-wrap [overflow-wrap:anywhere] sm:p-6 sm:text-sm"
          tabindex="0"
          :aria-label="t('hero.configTitle')"
        >{{ config }}</pre>
      </figure>
      <figure class="min-w-0">
        <figcaption class="border-b px-4 py-2 font-mono text-xs text-muted-foreground">
          {{ t('hero.terminalTitle') }}
        </figcaption>
        <pre
          class="p-4 font-mono text-xs leading-relaxed whitespace-pre-wrap [overflow-wrap:anywhere] sm:p-6 sm:text-sm"
          tabindex="0"
          :aria-label="t('hero.terminalTitle')"
        >{{ commands }}</pre>
      </figure>
    </div>
  </WindowFrame>
</template>
