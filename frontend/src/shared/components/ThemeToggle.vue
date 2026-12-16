<script setup lang="ts">
import { computed } from 'vue';
import { theme, toggleTheme } from '@/core/theme';

const isDark = computed(() => theme.value === 'dark');
const label = computed(() => (isDark.value ? 'Светлая тема' : 'Тёмная тема'));
</script>

<template>
  <button
    type="button"
    class="btn small ghost theme-toggle"
    :title="label"
    :aria-label="label"
    :aria-pressed="isDark"
    @click="toggleTheme"
  >
    <svg v-if="isDark" class="theme-icon" viewBox="0 0 24 24" aria-hidden="true">
      <circle cx="12" cy="12" r="4.2" fill="currentColor" />
      <g stroke="currentColor" stroke-width="2" stroke-linecap="round">
        <path d="M12 2.5v2.2M12 19.3v2.2M4.6 4.6l1.6 1.6M17.8 17.8l1.6 1.6M2.5 12h2.2M19.3 12h2.2M4.6 19.4l1.6-1.6M17.8 6.2l1.6-1.6" />
      </g>
    </svg>
    <svg v-else class="theme-icon" viewBox="0 0 24 24" aria-hidden="true">
      <path
        d="M20.5 14.6A8.7 8.7 0 0 1 9.4 3.5a8.8 8.8 0 1 0 11.1 11.1Z"
        fill="currentColor"
      />
    </svg>
    <span class="theme-label">{{ isDark ? 'Светлая' : 'Тёмная' }}</span>
  </button>
</template>
