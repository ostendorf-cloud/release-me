<!-- SPDX-License-Identifier: Apache-2.0 -->
<script setup lang="ts">
import { product } from '../../shared/settings'
// The footer of the UI library. The imprint and the privacy policy are the pages the settings of the
// running image name, and they are absent otherwise.
const { t } = useI18n()
const links = useSiteLinks()
const year = new Date().getFullYear()

const projectLinks = computed(() =>
  [
    { to: links.value.verify, label: t('footer.verify') },
    { to: links.value.license, label: t('footer.licenseLink') },
  ].filter((item): item is { to: string; label: string } => item.to !== null),
)
</script>

<template>
  <CustomSiteFooter
    :copyright="t('footer.copyright', { year, product })"
    :repository-url="links.repository ?? ''"
    :docs-url="links.docs ?? ''"
    :imprint-url="links.imprint ?? ''"
    :privacy-url="links.privacy ?? ''"
    :repository-label="t('footer.github')"
    :docs-label="t('footer.docs')"
    :imprint-label="t('footer.imprint')"
    :privacy-label="t('footer.privacy')"
    :links-label="t('footer.label')"
    :legal-label="t('footer.legalLabel')"
    :links="projectLinks"
  >
    <span class="flex items-center gap-2 text-base font-semibold text-foreground">
      <BrandMark />
      {{ product }}
    </span>
    <p>{{ t('footer.license') }}</p>
  </CustomSiteFooter>
</template>
