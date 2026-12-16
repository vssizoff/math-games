<script setup lang="ts">
import { computed } from 'vue';

const props = defineProps<{
  modelValue: Record<string, any>;
  gameId?: string;
  mode?: 'create' | 'edit';
}>();

const emit = defineEmits<{
  (e: 'update:modelValue', value: Record<string, any>): void;
}>();

const rounds = computed({
  get: () => Number(props.modelValue?.rounds ?? 3),
  set: (v: number) => emit('update:modelValue', { ...props.modelValue, rounds: Number(v) }),
});
const roundDuration = computed({
  get: () => Number(props.modelValue?.round_duration ?? 60),
  set: (v: number) => emit('update:modelValue', { ...props.modelValue, round_duration: Number(v) }),
});
const penalty = computed({
  get: () => Number(props.modelValue?.penalty ?? 5),
  set: (v: number) => emit('update:modelValue', { ...props.modelValue, penalty: Number(v) }),
});
</script>

<template>
  <div class="stack">
    <div class="form-grid">
      <label class="field">
        Количество раундов
        <input v-model.number="rounds" type="number" min="1" max="10" step="1" />
        <span class="hint">От 1 до 10</span>
      </label>
      <label class="field">
        Длительность раунда, сек
        <input v-model.number="roundDuration" type="number" min="1" max="3600" step="1" />
        <span class="hint">От 1 до 3600 секунд</span>
      </label>
      <label class="field">
        Штраф за неудачную попытку
        <input v-model.number="penalty" type="number" min="0" max="1000" step="1" />
        <span class="hint">Баллы, которые вычитаются при outcome = failed</span>
      </label>
    </div>
    <p class="muted small" style="margin: 0">
      После последнего раунда игра автоматически завершается. Настройки можно изменить из вкладки «Настройки» ведущего, пока не идёт раунд.
    </p>
  </div>
</template>
