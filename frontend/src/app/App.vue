<script setup lang="ts">
import { RouterView, useRoute } from 'vue-router';
import AppShell from '@/shared/components/AppShell.vue';

const route = useRoute();
</script>

<template>
  <RouterView v-slot="{ Component }">
    <template v-if="Component">
      <component :is="Component" v-if="route.meta.plain" :key="route.path" />
      <AppShell v-else>
        <component :is="Component" :key="route.path" />
      </AppShell>
    </template>
  </RouterView>
</template>
