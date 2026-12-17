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

function enabled(type: string): boolean {
  return !finished.value && !actionBusy.value && actions.value[type]?.enabled === true;
}

const startAction = computed<{ type: string; label: string }>(() => {
  if (currentRound.value > 0 && status.value === 'published' && nextRound.value) {
    return { type: 'round.next', label: 'Начать следующий раунд' };
  }
  return { type: 'round.start', label: 'Начать раунд' };
});

async function act(type: string, payload: Record<string, any> = {}) {
  actionError.value = '';
  if (!enabled(type)) return;
  actionBusy.value = type;
  try {
    await ctx.runAction(type, payload);
    if (type === 'round.publish_results') ctx.notify('success', 'Результаты раунда опубликованы');
    if (type === 'round.finish') ctx.notify('info', 'Раунд передан на проверку');
    await ctx.refreshView();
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
    <div v-if="game?.finished" class="alert info">
      Игра завершена — изменения недоступны, экран класса показывает итоговые результаты.
    </div>

    <section class="card regatta-control-card">
      <div class="section-title">
        <div>
          <h2 style="margin: 0">Ход регаты</h2>
          <div class="muted small">
            Раунд {{ currentRound || '—' }} из {{ roundCount }} · {{ statusLabel }}
          </div>
        </div>
        <div class="row" style="align-items: center; gap: 12px">
          <span class="badge" :class="status === 'running' ? 'success' : status === 'published' ? 'accent' : ''">
            {{ statusLabel }}
          </span>
          <span v-if="status === 'running' || status === 'paused'" class="regatta-presenter-clock">
            <template v-if="expired">Время вышло</template>
            <template v-else>
              <AnimatedNumber :value="timeText" />
              <span v-if="status === 'paused'" class="regatta-pause-chip">Пауза</span>
            </template>
          </span>
          <span v-else-if="status === 'checking'" class="regatta-presenter-clock time-out-text">Время вышло</span>
        </div>
      </div>

      <div class="regatta-round-meta">
        <span>Длительность: {{ Math.round(Number(round?.duration_seconds || 0) / 60) }} мин</span>
        <span v-if="Number(round?.added_seconds || 0) > 0">
          Добавлено: {{ Math.round(Number(round.added_seconds) / 60) }} мин
        </span>
        <span v-if="round">Статус раунда: {{ round.status }}</span>
      </div>

      <div v-if="actionError" class="alert error" style="margin-bottom: 12px">{{ actionError }}</div>

      <div class="regatta-action-row">
        <button
          class="btn primary"
          data-action="start"
          :disabled="!enabled(startAction.type)"
          @click="act(startAction.type, { round: nextRound || undefined })"
        >
          {{ actionBusy === startAction.type ? 'Запуск…' : startAction.label }}
        </button>
        <button class="btn" data-action="pause" :disabled="!enabled('round.pause')" @click="act('round.pause')">
          Пауза
        </button>
        <button class="btn" data-action="resume" :disabled="!enabled('round.resume')" @click="act('round.resume')">
          Продолжить
        </button>
        <button
          class="btn danger"
          data-action="finish"
          :disabled="!enabled('round.finish')"
          @click="finishConfirm = true"
        >
          Завершить раунд
        </button>
        <button
          class="btn primary"
          data-action="publish"
          :disabled="!enabled('round.publish_results')"
          @click="act('round.publish_results', { round: currentRound })"
        >
          Показать результаты
        </button>
      </div>

      <div class="regatta-extend-row">
        <span class="muted small">Продлить время:</span>
        <button class="btn small" data-action="extend-1" :disabled="!enabled('round.extend')" @click="extendBy(1)">+1 мин</button>
        <button class="btn small" data-action="extend-2" :disabled="!enabled('round.extend')" @click="extendBy(2)">+2 мин</button>
        <button class="btn small" data-action="extend-5" :disabled="!enabled('round.extend')" @click="extendBy(5)">+5 мин</button>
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
        <button class="btn small" data-action="extend-custom" :disabled="!enabled('round.extend')" @click="extendCustom">
          Продлить на минуты
        </button>
      </div>

      <div v-if="finished" class="alert info" style="margin-top: 12px">Игра завершена.</div>
    </section>

    <section v-if="publishedRounds.length > 0" class="card">
      <div class="section-title">
        <div>
          <h2 style="margin: 0">{{ view.all_published ? 'Итоговая таблица' : 'Опубликованные результаты' }}</h2>
          <div class="muted small">
            Только опубликованные раунды; изменения баллов вносятся на вкладке «Оценивание» и сразу обновляют таблицу.
          </div>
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
  gap: 12px;
}
.regatta-presenter-clock {
  font-size: 2rem;
  font-weight: 800;
  font-variant-numeric: tabular-nums;
  display: inline-flex;
  align-items: center;
  gap: 10px;
}
.regatta-pause-chip {
  padding: 2px 8px;
  border-radius: 999px;
  border: 1px solid rgba(251, 191, 36, 0.5);
  background: rgba(180, 83, 9, 0.15);
  color: #fde68a;
  font-size: 0.55em;
  text-transform: uppercase;
  letter-spacing: 0.06em;
}
.time-out-text {
  color: #ef4444;
  font-size: 1.35rem;
}
.regatta-round-meta {
  display: flex;
  gap: 14px;
  flex-wrap: wrap;
  color: var(--muted, #64748b);
  font-size: 0.82rem;
}
.regatta-action-row,
.regatta-extend-row {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.regatta-extend-input {
  width: 86px;
  min-width: 86px;
}
</style>
