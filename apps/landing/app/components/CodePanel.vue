<!-- SPDX-License-Identifier: Apache-2.0 -->
<script setup lang="ts">
import { Check, Copy } from '@lucide/vue'

// A window with a title bar, the text of a snippet and a button that copies it. The bar holds the
// controls the caller puts in the slot. The text comes from the caller, the labels from the message
// files. The snippet wraps instead of scrolling, so it reads on a phone.
const props = defineProps<{ code: string; label: string }>()

const { t } = useI18n()
const copied = ref(false)
let timer: ReturnType<typeof setTimeout> | undefined

async function copy() {
  try {
    await navigator.clipboard.writeText(props.code)
  } catch {
    // The clipboard can be blocked. The button then does nothing, and the text stays selectable.
    return
  }
  copied.value = true
  clearTimeout(timer)
  timer = setTimeout(() => {
    copied.value = false
  }, 2000)
}

onBeforeUnmount(() => clearTimeout(timer))
</script>

<template>
  <div class="overflow-hidden rounded-xl border bg-card text-left shadow-sm">
    <div class="flex flex-wrap items-center gap-2 border-b bg-muted/60 px-3 py-2">
      <slot name="bar" />
      <UiButton class="ml-auto" variant="ghost" size="sm" type="button" @click="copy">
        <Check v-if="copied" aria-hidden="true" />
        <Copy v-else aria-hidden="true" />
        {{ copied ? t('code.copied') : t('code.copy') }}
      </UiButton>
    </div>
    <pre
      class="overflow-x-auto p-4 font-mono text-xs leading-relaxed whitespace-pre-wrap [overflow-wrap:anywhere] sm:p-5 sm:text-sm"
      tabindex="0"
      :aria-label="label"
    >{{ code }}</pre>
    <span class="sr-only" role="status">{{ copied ? t('code.copied') : '' }}</span>
  </div>
</template>
