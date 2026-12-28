<!-- SPDX-License-Identifier: Apache-2.0 -->
<script setup lang="ts">
import { product } from '../../shared/settings'
import { operatorPlaceholders } from '#ui/operator'
import { buildLegalHead } from '../../shared/seo'

// The imprint of the UI library. The deployment sets the operator when the image starts.
const { t, locale } = useI18n()
const switchLocalePath = useSwitchLocalePath()
const settings = useSiteSettings()

useHead(() =>
  buildLegalHead({
    settings,
    locale: locale.value,
    path: '/imprint',
    title: t('imprint.title'),
    description: t('imprint.description', { product }),
  }),
)
</script>

<template>
  <CustomLegalPage
    :title="t('imprint.title')"
    :locale="locale"
    :operator="operatorPlaceholders"
    :missing-label="t('legal.missing')"
    :german-to="switchLocalePath('de-DE')"
  >
    <CustomLegalOperator kind="imprint" :locale="locale" :operator="operatorPlaceholders" />
  </CustomLegalPage>
</template>
