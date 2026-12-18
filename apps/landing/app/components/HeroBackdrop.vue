<!-- SPDX-License-Identifier: Apache-2.0 -->
<script setup lang="ts">
// The background of the hero: three soft lights, a grid and a commit graph, branches that leave the
// main line and merge back into it. It is decoration, so it is hidden from assistive technology,
// takes no pointer events and sits behind the text. The colors are tokens (landing.css). The dashes
// on the branches move slowly, and stop when the visitor asks for less motion.
const lanes = [
  'M-40 430 H420 C490 430 490 350 560 350 H900 C970 350 970 430 1040 430 H1480',
  'M-40 530 H180 C240 530 240 480 300 480 H700 C760 480 760 530 820 530 H1480',
  'M-40 330 H120 C180 330 180 270 240 270 H460',
  'M980 270 H1200 C1260 270 1260 330 1320 330 H1480',
]
const commits = [
  [120, 430],
  [330, 430],
  [560, 350],
  [740, 350],
  [1040, 430],
  [1300, 430],
  [300, 480],
  [520, 480],
  [820, 530],
  [1180, 530],
  [240, 270],
  [1200, 270],
]
</script>

<template>
  <div class="pointer-events-none absolute inset-0 -z-10 overflow-hidden" aria-hidden="true">
    <div class="backdrop-glow absolute inset-0" />
    <div class="backdrop-grid absolute inset-0 text-foreground" />
    <svg
      class="backdrop-graph absolute inset-x-0 bottom-0 h-full w-full min-w-[90rem] -translate-x-1/2 text-foreground left-1/2"
      viewBox="0 0 1440 640"
      preserveAspectRatio="xMidYMax slice"
      fill="none"
      focusable="false"
    >
      <g class="stroke-primary/20" stroke-width="2" stroke-linecap="round">
        <path v-for="lane in lanes" :key="lane" :d="lane" />
      </g>
      <g class="commit-flow stroke-primary/60" stroke-width="2" stroke-linecap="round">
        <path v-for="lane in lanes" :key="`flow-${lane}`" :d="lane" />
      </g>
      <g class="fill-background stroke-primary/50" stroke-width="2">
        <circle v-for="[x, y] in commits" :key="`${x}-${y}`" :cx="x" :cy="y" r="6" />
      </g>
    </svg>
  </div>
</template>
