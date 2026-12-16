<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { usePresenterContext } from '@/core/tabs/contracts';
import { errorMessage } from '@/core/api';

const ctx = usePresenterContext();
const now = ref(Date.now());
const fetchedAt = ref(Date.now());
let timer: number | null = null;
onMounted(() => {
  timer = window.setInterval(() => {
    now.value = Date.now();
  }, 250);
});
onBeforeUnmount(() => {
  if (timer !== null) window.clearInterval(timer);
});
watch(
  () => ctx.revision.value,
  () => {
    fetchedAt.value = Date.now();
  },
);

const view = computed<any>(() => ctx.view.value || {});
const game = computed(() => ctx.game.value);
const phase = computed<string>(() => view.value.phase || 'idle');
const round = computed<number>(() => Number(view.value.round || 0));
const total = computed<number>(() => Number(view.value.rounds_total || 1));
const scores = computed<any[]>(() => (Array.isArray(view.value.scores) ? view.value.scores : []));

const remainingMs = computed(() => {
  if (phase.value !== 'round') return 0;
  const deadline = Number(view.value.deadline_ms || 0);
  const serverNow = Number(view.value.now_ms || 0) + (now.value - fetchedAt.value);
  return Math.max(0, deadline - serverNow);
});
const remainingText = computed(() => {
  const seconds = Math.ceil(remainingMs.value / 1000);
  const m = Math.floor(seconds / 60);
  const s = seconds % 60;
  return `${m}:${String(s).padStart(2, '0')}`;
});

const busy = ref(false);
const error = ref('');

async function act(type: string) {
  error.value = '';
  busy.value = true;
  try {
    const payload: Record<string, any> = {};
    if (type === 'round.start') {
      payload.round = round.value + 1;
    }
    await ctx.runAction(type, payload);
  } catch (e) {
    error.value = errorMessage(e);
  } finally {
    busy.value = false;
  }
  await ctx.refreshView();
}

const canStart = computed(() => view.value.can_start === true && !busy.value);
const canFinish = computed(() => view.value.actions?.find((a: any) => a.type === 'round.finish')?.enabled === true && !busy.value);
const phaseText = computed(() => {
  if (phase.value === 'round') return `Раунд ${round.value} из ${total.value}`;
  if (phase.value === 'finished') return 'Все раунды завершены';
  return round.value === 0 ? 'Игра ещё не начата' : `Раунд ${round.value} завершён`;
});
</script>

<template>
  <div class="stack">
    <div v-if="ctx.runtimeError.value" class="alert error">
      Ошибка runtime игры: {{ ctx.runtimeError.value }}. Откройте вкладку «Состояние», чтобы пересоздать runtime или исправить state.
    </div>
    <div v-if="game?.finished" class="alert info">Игра завершена — изменения недоступны, экран класса показывает итоговые результаты.</div>

    <div class="card">
      <div class="section-title">
        <div>
          <h2 style="margin: 0">Ход игры</h2>
          <div class="muted small">{{ phaseText }}</div>
        </div>
        <div class="row">
          <span class="badge" :class="phase === 'round' ? 'success' : phase === 'finished' ? 'accent' : ''">
            {{ phase === 'round' ? 'Раунд идёт' : phase === 'finished' ? 'Завершено' : 'Ожидание' }}
          </span>
          <span v-if="phase === 'round'" class="timer-big">{{ remainingText }}</span>
        </div>
      </div>

      <div v-if="error" class="alert error" style="margin-bottom: 12px">{{ error }}</div>

      <div class="row" style="margin-bottom: 16px">
        <button class="btn primary" :disabled="!canStart" @click="act('round.start')">
          Начать раунд {{ Math.min(round + 1, total) }}
        </button>
        <button class="btn" :disabled="!canFinish" @click="act('round.finish')">Завершить раунд</button>
        <span class="muted small">Длительность раунда: {{ view.round_duration || 60 }} сек · штраф: {{ view.penalty ?? 0 }}</span>
      </div>

      <div class="score-grid">
        <div v-for="row in scores" :key="row.team_id" class="score-card" :class="{ inactive: row.active === false }">
          <div class="team-name">Команда {{ row.team_number }}<span v-if="row.active === false"> (неактивна)</span></div>
          <div class="score-value">{{ row.score }}</div>
        </div>
      </div>
      <div v-if="scores.length === 0" class="empty">Нет команд. Добавьте команды на вкладке ведущего.</div>
    </div>

    <div class="card tight">
      <div class="muted small">
        Попытки и материалы вводятся в блоке «Оценивание» выше. Баллы за попытки и штрафы применяются в Lua-логике игры.
      </div>
    </div>
  </div>
</template>
