<script setup lang="ts">
import { computed } from 'vue';
import type { ConnectionStatus } from '@/core/websocket/client';

const props = defineProps<{ status: ConnectionStatus }>();

const label = computed(() => {
  switch (props.status) {
    case 'connected':
      return 'В сети';
    case 'connecting':
      return 'Подключение…';
    case 'reconnecting':
      return 'Переподключение…';
    default:
      return 'Нет соединения';
  }
});
</script>

<template>
  <span class="conn" :class="status" :title="'WebSocket: ' + status">
    <span class="dot"></span>
    {{ label }}
  </span>
</template>
