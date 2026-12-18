<script setup lang="ts">
withDefaults(
  defineProps<{
    open: boolean;
    title?: string;
    message?: string;
    confirmLabel?: string;
    cancelLabel?: string;
    danger?: boolean;
    busy?: boolean;
  }>(),
  {
    title: 'Подтвердите действие',
    message: '',
    confirmLabel: 'Подтвердить',
    cancelLabel: 'Отмена',
    danger: false,
    busy: false,
  },
);

const emit = defineEmits<{
  (e: 'confirm'): void;
  (e: 'cancel'): void;
}>();
</script>

<template>
  <div v-if="open" class="modal-backdrop" @click.self="!busy && emit('cancel')">
    <div class="modal" role="dialog" aria-modal="true" :aria-label="title">
      <div class="modal-header">
        <h3>{{ title }}</h3>
      </div>
      <div v-if="message" style="white-space: pre-line">{{ message }}</div>
      <slot />
      <div class="modal-footer">
        <button class="btn" :disabled="busy" @click="emit('cancel')">{{ cancelLabel }}</button>
        <button class="btn" :class="danger ? 'danger' : 'primary'" :disabled="busy" @click="emit('confirm')">
          {{ busy ? 'Выполняется…' : confirmLabel }}
        </button>
      </div>
    </div>
  </div>
</template>
