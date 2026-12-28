<!-- SPDX-License-Identifier: Apache-2.0 -->
<script setup lang="ts">
import { product } from '../../shared/settings'
import { installMethods, snippets, useInstallChoice, type InstallMethod } from '../composables/useInstallChoice'

// The hero control: choose how to install or run release-me and copy the snippet. A native select
// works with the keyboard and with a screen reader without extra code. The CI example further down
// follows the choice.
const { t } = useI18n()
const { method, chooseMethod } = useInstallChoice()

const names: Record<InstallMethod, string> = {
  homebrew: 'install.method.homebrew',
  'github-action': 'install.method.githubAction',
  'gitlab-ci': 'install.method.gitlabCi',
  container: 'install.method.container',
  binary: 'install.method.binary',
}

function onChange(value: unknown) {
  const next = installMethods.find((item) => item === value)
  if (next) chooseMethod(next)
}
</script>

<template>
  <CodePanel :code="snippets[method]" :label="t('install.snippet', { method: t(names[method]) })">
    <template #bar>
      <label for="install-method" class="sr-only">{{ t('install.label', { product }) }}</label>
      <UiNativeSelect id="install-method" class="min-w-52" :model-value="method" @update:model-value="onChange">
        <UiNativeSelectOption v-for="item in installMethods" :key="item" :value="item">
          {{ t(names[item]) }}
        </UiNativeSelectOption>
      </UiNativeSelect>
    </template>
  </CodePanel>
</template>
