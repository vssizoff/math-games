<script setup lang="ts">
import { computed } from 'vue';

const props = defineProps<{
  value: string | number;
  ariaLabel?: string;
}>();

const text = computed(() => String(props.value));
const chars = computed(() => Array.from(text.value));
</script>

<template>
  <span class="animated-number" :aria-label="ariaLabel || text" role="text">
    <span v-for="(ch, index) in chars" :key="index" class="digit-slot">
      <Transition name="digit">
        <span :key="index + '-' + ch" class="digit" aria-hidden="true">{{ ch }}</span>
      </Transition>
    </span>
  </span>
</template>

<style scoped>
.animated-number {
  display: inline-flex;
  align-items: baseline;
  font-variant-numeric: tabular-nums;
  line-height: 1;
  white-space: nowrap;
}
.digit-slot {
  position: relative;
  display: inline-block;
  width: var(--digit-width, auto);
  min-width: var(--digit-width, 0.58em);
  text-align: center;
  overflow: hidden;
  vertical-align: bottom;
}
.digit {
  display: inline-block;
  width: 100%;
  will-change: transform, opacity;
}
.digit-enter-active,
.digit-leave-active {
  transition: transform 0.28s cubic-bezier(0.22, 0.61, 0.36, 1), opacity 0.22s ease;
}
.digit-enter-from {
  transform: translateY(65%);
  opacity: 0;
}
.digit-leave-to {
  transform: translateY(-65%);
  opacity: 0;
}
.digit-leave-active {
  position: absolute;
  left: 0;
  right: 0;
  top: 0;
}
@media (prefers-reduced-motion: reduce) {
  .digit-enter-active,
  .digit-leave-active {
    transition: none;
  }
}
</style>
