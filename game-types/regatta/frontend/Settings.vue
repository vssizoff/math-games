<script setup lang="ts">
import { computed, inject, onMounted } from 'vue';
import { PRESENTER_CONTEXT_KEY, type PresenterContext } from '@/core/tabs/contracts';
import {
  DEFAULT_MAX_SCORE,
  MAX_ROUNDS,
  TASK_LETTERS,
  defaultRegattaSettings,
  normalizeSettings,
  type RegattaSettings,
  type RoundSettings,
} from './utils';

const props = defineProps<{
  modelValue: Record<string, any>;
  gameId?: string;
  mode?: 'create' | 'edit';
}>();

const emit = defineEmits<{
  (e: 'update:modelValue', value: Record<string, any>): void;
}>();

const settings = computed<RegattaSettings>(() => {
  if (!props.modelValue || Object.keys(props.modelValue).length === 0) {
    return defaultRegattaSettings();
  }
  return normalizeSettings(props.modelValue);
});

const isEdit = computed(() => props.mode === 'edit');
const presenterCtx = inject<PresenterContext | null>(PRESENTER_CONTEXT_KEY, null);
const roundDurationLocked = computed(() => {
  if (!isEdit.value || !presenterCtx) return false;
  const view = presenterCtx.view.value || {};
  return (
    Number(view.current_round || 0) > 0 ||
    view.phase === 'playing' ||
    view.phase === 'finished' ||
    !!presenterCtx.game.value?.finished
  );
});
const TASK_KEYS: ReadonlyArray<'a' | 'g' | 'l'> = ['a', 'g', 'l'];

onMounted(() => {
  if (!props.modelValue || Object.keys(props.modelValue).length === 0) {
    emit('update:modelValue', defaultRegattaSettings());
  }
});

function durationMinutes(round: RoundSettings): number {
  return Math.max(1, Math.round(Number(round.duration_seconds || 0) / 60));
}

function emitCopy(next: RegattaSettings) {
  emit('update:modelValue', JSON.parse(JSON.stringify(next)));
}

function readNumber(event: Event, previous: number, min: number, max: number): number {
  const input = event.target as HTMLInputElement;
  const raw = input.valueAsNumber;
  const value = Number.isFinite(raw) ? Math.min(max, Math.max(min, Math.round(raw))) : previous;
  input.value = String(value);
  return value;
}

function setRoundCount(event: Event) {
  const base = settings.value;
  const count = readNumber(event, base.round_count, 1, MAX_ROUNDS);
  const rounds: RoundSettings[] = [];
  for (let i = 0; i < count; i += 1) {
    const existing = base.rounds[i];
    rounds.push(
      existing
        ? { ...existing, number: i + 1 }
        : {
            number: i + 1,
            duration_seconds: 900,
            max_scores: { a: DEFAULT_MAX_SCORE, g: DEFAULT_MAX_SCORE, l: DEFAULT_MAX_SCORE },
          },
    );
  }
  emitCopy({ schema_version: 1, round_count: count, rounds });
}

function updateDuration(index: number, event: Event) {
  const next = normalizeSettings(JSON.parse(JSON.stringify(settings.value)));
  const round = next.rounds[index];
  const previous = durationMinutes(round);
  const minutes = readNumber(event, previous, 1, 1440);
  if (minutes === previous) return;
  round.duration_seconds = minutes * 60;
  emitCopy(next);
}

function updateMaxScore(index: number, key: 'a' | 'g' | 'l', event: Event) {
  const next = normalizeSettings(JSON.parse(JSON.stringify(settings.value)));
  const scores = next.rounds[index].max_scores;
  scores[key] = readNumber(event, scores[key], 0, 1000000);
  emitCopy(next);
}
</script>

<template>
  <div class="stack regatta-settings">
    <div class="row" style="gap: 14px; align-items: flex-end; flex-wrap: wrap">
      <label class="field" style="max-width: 220px">
        Количество раундов
        <input
          :value="settings.round_count"
          type="number"
          min="1"
          :max="MAX_ROUNDS"
          step="1"
          :disabled="isEdit"
          @change="setRoundCount"
        />
        <span class="hint">От 1 до {{ MAX_ROUNDS }}; в каждом раунде ровно 3 задачи: А, Г, Л</span>
      </label>
    </div>

    <div class="regatta-rounds-list">
      <div v-for="(round, index) in settings.rounds" :key="round.number" class="regatta-round-card">
        <div class="regatta-round-title">Раунд {{ round.number }}</div>
        <div class="form-grid regatta-round-grid">
          <label class="field">
            Длительность, мин
            <input
              :value="durationMinutes(round)"
              type="number"
              min="1"
              max="1440"
              step="1"
              :disabled="roundDurationLocked"
              @change="updateDuration(index, $event)"
            />
          </label>
          <label v-for="(letter, slot) in TASK_LETTERS" :key="letter" class="field">
            Макс. балл {{ letter }}{{ round.number }}
            <input
              :value="round.max_scores[TASK_KEYS[slot]]"
              type="number"
              min="0"
              max="1000000"
              step="1"
              :disabled="isEdit"
              @change="updateMaxScore(index, TASK_KEYS[slot], $event)"
            />
          </label>
        </div>
      </div>
    </div>

    <p class="muted small" style="margin: 0">
      Задачи А1, Г1, Л1, А2, Г2, Л2… создаются через ядро при создании игры. Максимальные баллы и число раундов
      фиксируются при создании, длительности — до начала первого раунда; после старта игры настройки недоступны для
      изменения. Баллы попыток — целые числа от 0 до максимума задачи.
    </p>
  </div>
</template>

<style scoped>
.regatta-rounds-list {
  display: grid;
  gap: 12px;
}
.regatta-round-card {
  border: 1px solid var(--border, rgba(148, 163, 184, 0.3));
  border-radius: 12px;
  padding: 12px;
}
.regatta-round-title {
  font-weight: 700;
  margin-bottom: 8px;
}
.regatta-round-grid {
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 120px), 1fr));
  gap: 8px;
}
</style>
