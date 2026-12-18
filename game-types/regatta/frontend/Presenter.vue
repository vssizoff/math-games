<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { errorMessage } from '@/core/api';
import { usePresenterContext } from '@/core/tabs/contracts';
import ConfirmDialog from '@/shared/components/ConfirmDialog.vue';
import AnimatedNumber from './components/AnimatedNumber.vue';
import ResultsTable from './components/ResultsTable.vue';
import {
  computeRemainingMs,
  formatClockFromMs,
  normalizeSettings,
  viewArray,
} from './utils';

const ctx = usePresenterContext();

const now = ref(Date.now());
const fetchedAt = ref(Date.now());
let ticker: number | null = null;

watch(
  () => ctx.view.value,
  () => {
    const at = Date.now();
    fetchedAt.value = at;
    now.value = at;
  },
  { immediate: true },
);

onMounted(() => {
  ticker = window.setInterval(() => {
    now.value = Date.now();
  }, 200);
});

onBeforeUnmount(() => {
  if (ticker !== null) window.clearInterval(ticker);
});

const view = computed<any>(() => ctx.view.value || {});
const game = computed(() => ctx.game.value);
const settings = computed(() => normalizeSettings(view.value.settings));
const round = computed<any | null>(() => view.value.round || null);
const status = computed<string>(() => round.value?.status || 'waiting');
const finished = computed<boolean>(() => !!game.value?.finished || !!view.value.finished || view.value.phase === 'finished');
const roundCount = computed<number>(() => Number(view.value.round_count || settings.value.round_count || 1));
const currentRound = computed<number>(() => Number(view.value.current_round || round.value?.number || 0));
const nextRound = computed<number | null>(() => {
  if (view.value.next_round != null) return Number(view.value.next_round);
  return currentRound.value < roundCount.value ? currentRound.value + 1 : null;
});
const remainingMs = computed(() => computeRemainingMs(view.value, now.value, fetchedAt.value));
const expired = computed(() => status.value === 'checking' || (status.value === 'running' && remainingMs.value <= 0));
const pausedOrChecking = computed(() => status.value === 'paused' || expired.value);
const timeText = computed(() => formatClockFromMs(remainingMs.value));
const publishedRounds = computed<any[]>(() => viewArray<any>(view.value.published_rounds));

const statusLabel = computed(() => {
  switch (status.value) {
    case 'running':
      return 'Раунд идёт';
    case 'paused':
      return 'Пауза';
    case 'checking':
      return 'Проверка';
    case 'published':
      return 'Результаты опубликованы';
    default:
      return 'Ожидание старта';
  }
});

const actions = computed<Record<string, any>>(() => {
  const map: Record<string, any> = {};
  for (const action of viewArray(view.value.actions)) map[action.type] = action;
  return map;
});

const actionBusy = ref('');
const actionError = ref('');

function available(type: string): boolean {
  return !finished.value && actions.value[type]?.enabled === true;
}

function enabled(type: string): boolean {
  return !actionBusy.value && available(type);
}

const startAction = computed<{ type: string; label: string }>(() => {
  if (currentRound.value > 0 && status.value === 'published' && nextRound.value) {
    return { type: 'round.next', label: 'Начать следующий раунд' };
  }
  return { type: 'round.start', label: 'Начать раунд' };
});

const hasRoundActions = computed(() => [startAction.value.type, 'round.pause', 'round.resume', 'round.finish', 'round.publish_results'].some(available));

async function act(type: string, payload: Record<string, any> = {}) {
  actionError.value = '';
  if (!enabled(type)) return;
  actionBusy.value = type;
  try {
    await ctx.runAction(type, payload);
    if (type === 'round.publish_results') ctx.notify('success', 'Результаты раунда опубликованы');
    if (type === 'round.finish') ctx.notify('info', 'Раунд передан на проверку');
  } catch (e) {
    actionError.value = errorMessage(e);
    ctx.notify('error', actionError.value);
  } finally {
    actionBusy.value = '';
  }
}

const finishConfirm = ref(false);
const extendMinutes = ref<number | null>(3);

function extendBy(minutes: number) {
  if (!enabled('round.extend')) return;
  void act('round.extend', { minutes });
}

function extendCustom() {
  const minutes = Number(extendMinutes.value);
  if (!Number.isInteger(minutes) || minutes < 1 || minutes > 1440) {
    actionError.value = 'Введите целое число минут от 1 до 1440';
    return;
  }
  extendBy(minutes);
}
</script>

<template>
  <div class="stack regatta-presenter">
    <div v-if="ctx.runtimeError.value" class="alert error">
      Ошибка runtime игры: {{ ctx.runtimeError.value }}. Откройте вкладку «Состояние», чтобы пересоздать runtime или исправить state.
    </div>
    <div v-if="finished" class="alert info">
      Игра завершена — изменения недоступны, экран класса показывает итоговые результаты.
    </div>

    <section class="card regatta-control-card">
      <div class="section-title regatta-control-heading">
        <div>
          <h2 style="margin: 0">Ход регаты</h2>
          <div class="muted small">
            {{ currentRound ? `Раунд ${currentRound} из ${roundCount}` : `Раундов: ${roundCount}` }}
          </div>
        </div>
        <div v-if="!finished" class="row regatta-control-status">
          <span class="badge" :class="pausedOrChecking ? 'warning' : status === 'running' ? 'success' : status === 'published' ? 'accent' : ''">
            {{ expired ? 'Проверка' : statusLabel }}
          </span>
          <span v-if="expired" class="time-out-text">Время вышло</span>
          <span v-else-if="status === 'running' || status === 'paused'" class="regatta-presenter-clock">
            <AnimatedNumber :value="timeText" />
          </span>
        </div>
      </div>

      <div v-if="round && !finished" class="regatta-round-meta">
        <span>Длительность: {{ Math.round(Number(round?.duration_seconds || 0) / 60) }} мин</span>
        <span v-if="Number(round?.added_seconds || 0) > 0">
          Добавлено: {{ Math.round(Number(round.added_seconds) / 60) }} мин
        </span>
      </div>

      <div v-if="actionError" class="alert error" role="alert">{{ actionError }}</div>

      <div v-show="hasRoundActions" class="regatta-action-row">
        <button
          v-show="available(startAction.type)"
          class="btn primary"
          data-action="start"
          :disabled="!enabled(startAction.type)"
          @click="act(startAction.type, { round: nextRound || undefined })"
        >
          {{ actionBusy === startAction.type ? 'Запуск…' : startAction.label }}
        </button>
        <button v-show="available('round.pause')" class="btn" data-action="pause" :disabled="!enabled('round.pause')" @click="act('round.pause')">
          Пауза
        </button>
        <button v-show="available('round.resume')" class="btn primary" data-action="resume" :disabled="!enabled('round.resume')" @click="act('round.resume')">
          Продолжить
        </button>
        <button
          v-show="available('round.finish')"
          class="btn danger"
          data-action="finish"
          :disabled="!enabled('round.finish')"
          @click="finishConfirm = true"
        >
          Завершить раунд
        </button>
        <button
          v-show="available('round.publish_results')"
          class="btn primary"
          data-action="publish"
          :disabled="!enabled('round.publish_results')"
          @click="act('round.publish_results', { round: currentRound })"
        >
          Показать результаты
        </button>
      </div>

      <div v-show="available('round.extend')" class="regatta-extend-row">
        <div class="muted small">Продлить время</div>
        <div class="row regatta-extension-options">
          <button class="btn small" data-action="extend-1" :disabled="!enabled('round.extend')" @click="extendBy(1)">+1 мин</button>
          <button class="btn small" data-action="extend-2" :disabled="!enabled('round.extend')" @click="extendBy(2)">+2 мин</button>
          <button class="btn small" data-action="extend-5" :disabled="!enabled('round.extend')" @click="extendBy(5)">+5 мин</button>
          <form class="regatta-custom-extension" @submit.prevent="extendCustom">
            <input
              v-model.number="extendMinutes"
              class="regatta-extend-input"
              type="number"
              min="1"
              max="1440"
              step="1"
              :disabled="!enabled('round.extend')"
              aria-label="Минут продления"
            />
            <button type="submit" class="btn small" data-action="extend-custom" :disabled="!enabled('round.extend')">Добавить минуты</button>
          </form>
        </div>
      </div>
    </section>

    <section v-if="publishedRounds.length > 0" class="card">
      <div class="section-title">
        <div>
          <h2 style="margin: 0">{{ view.all_published ? 'Итоговая таблица' : 'Опубликованные результаты' }}</h2>
        </div>
      </div>
      <ResultsTable :view="view" compact />
    </section>

    <ConfirmDialog
      :open="finishConfirm"
      title="Завершить раунд досрочно?"
      message="Раунд перейдёт в состояние проверки, таймер остановится. Публикация результатов произойдёт только после нажатия «Показать результаты»."
      confirm-label="Завершить раунд"
      danger
      :busy="actionBusy === 'round.finish'"
      @confirm="finishConfirm = false; act('round.finish')"
      @cancel="finishConfirm = false"
    />
  </div>
</template>

<style scoped>
.regatta-control-card {
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.regatta-control-heading {
  margin-bottom: 0;
}
.regatta-control-status {
  gap: 6px 10px;
}
.regatta-presenter-clock {
  font-size: 2rem;
  font-weight: 800;
  font-variant-numeric: tabular-nums;
  display: inline-flex;
  align-items: center;
  gap: 10px;
}
.time-out-text {
  color: var(--danger-text);
  font-weight: 700;
}
.regatta-round-meta {
  display: flex;
  gap: 14px;
  flex-wrap: wrap;
  color: var(--muted, #64748b);
  font-size: 0.82rem;
}
.regatta-action-row,
.regatta-custom-extension {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.regatta-extend-row {
  display: grid;
  gap: 6px;
  padding-top: 10px;
  border-top: 1px solid var(--border);
}
.regatta-extension-options {
  gap: 6px;
}
.regatta-extend-input {
  width: 76px;
}
@media (max-width: 720px) {
  .regatta-action-row > .btn,
  .regatta-extension-options > .btn {
    flex: 1 1 auto;
  }
  .regatta-custom-extension {
    flex: 1 1 100%;
  }
  .regatta-custom-extension > .btn {
    flex: 1;
  }
}
</style>
