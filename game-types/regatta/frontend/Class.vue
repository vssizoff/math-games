<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import type { ConnectionStatus } from '@/core/websocket/client';
import type { EventDTO, GameDTO } from '@/core/api';
import AnimatedNumber from './components/AnimatedNumber.vue';
import ResultsTable from './components/ResultsTable.vue';
import {
  computeRemainingMs,
  formatClockFromMs,
  normalizeSettings,
  resolveClassMode,
} from './utils';

const props = defineProps<{
  gameId: string;
  game: GameDTO | null;
  view: any;
  revision: number;
  events: EventDTO[];
  wsStatus: ConnectionStatus;
  serverTime?: string;
}>();

const now = ref(Date.now());
const fetchedAt = ref(Date.now());
let ticker: number | null = null;

watch(
  () => [props.view, props.revision, props.serverTime],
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

const view = computed<any>(() => props.view || {});
const mode = computed(() => resolveClassMode(view.value));
const round = computed<any | null>(() => view.value.round || null);
const settings = computed(() => normalizeSettings(view.value.settings));
const status = computed<string>(() => round.value?.status || 'waiting');
const roundCount = computed<number>(() => Number(view.value.round_count || settings.value.round_count || 1));
const currentRound = computed<number>(() => Number(view.value.current_round || round.value?.number || 0));

const remainingMs = computed(() => computeRemainingMs(view.value, now.value, fetchedAt.value));
const expired = computed(() => status.value === 'checking' || (status.value === 'running' && remainingMs.value <= 0));
const paused = computed(() => status.value === 'paused');
const timeText = computed(() => formatClockFromMs(remainingMs.value));

const phaseLabel = computed(() => {
  switch (status.value) {
    case 'running':
      return 'Раунд идёт';
    case 'paused':
      return 'Пауза';
    case 'checking':
      return 'Проверка';
    case 'published':
      return 'Результаты';
    default:
      return 'Ожидание';
  }
});

const waitingTitle = computed(() => (view.value.finished ? 'Игра завершена' : 'Ожидание старта'));
</script>

<template>
  <div class="regatta-class" :class="[`mode-${mode}`, { finished: view.finished }]">
    <div v-if="wsStatus !== 'connected'" class="regatta-connection-warning">
      Соединение с сервером восстанавливается…
    </div>

    <Transition name="mode-switch" mode="out-in">
      <section v-if="mode === 'waiting'" key="waiting" class="regatta-viewport regatta-waiting">
        <div class="waiting-card">
          <div class="regatta-kicker">{{ game?.type_name || 'Регата' }}</div>
          <h1 class="waiting-title">{{ game?.name || 'Регата' }}</h1>
          <div class="waiting-status">{{ waitingTitle }}</div>
          <div class="waiting-meta">Раундов: {{ roundCount }} · по 3 задачи: А, Г, Л</div>
        </div>
      </section>

      <section v-else-if="mode === 'timer'" key="timer" class="regatta-viewport regatta-timer">
        <div class="timer-card">
          <header class="timer-header">
            <div>
              <div class="regatta-kicker">{{ game?.name || 'Регата' }}</div>
              <div class="round-title">Раунд {{ currentRound }} из {{ roundCount }}</div>
            </div>
            <span class="status-badge" :class="`status-${status}`">{{ phaseLabel }}</span>
          </header>

          <div class="timer-center">
            <template v-if="expired">
              <div class="time-out" data-testid="regatta-time-out">Время вышло</div>
            </template>
            <template v-else>
              <div class="timer-digits" data-testid="regatta-timer">
                <AnimatedNumber :value="timeText" :aria-label="`До конца раунда ${timeText}`" />
              </div>
              <div v-if="paused" class="pause-label" data-testid="regatta-pause-label">Пауза</div>
            </template>
          </div>

          <footer class="timer-footer">
            <span>Длительность: {{ Math.round(Number(round?.duration_seconds || 0) / 60) }} мин</span>
            <span v-if="Number(round?.added_seconds || 0) > 0">
              Добавлено: {{ Math.round(Number(round.added_seconds) / 60) }} мин
            </span>
          </footer>
        </div>
      </section>

      <section v-else key="table" class="regatta-viewport regatta-results">
        <header class="results-header">
          <div>
            <div class="regatta-kicker">{{ game?.type_name || 'Регата' }}</div>
            <h1 class="results-title">{{ game?.name || 'Регата' }}</h1>
          </div>
          <div class="results-header-right">
            <span v-if="view.all_published || view.finished" class="status-badge status-published">Итоги</span>
            <span v-else class="status-badge status-published">Раунд {{ currentRound }}</span>
          </div>
        </header>
        <ResultsTable :view="view" />
      </section>
    </Transition>
  </div>
</template>

<style scoped>
.regatta-class {
  min-height: min(78vh, 900px);
  color: #e2e8f0;
  position: relative;
  font-size: clamp(15px, 1.15vw, 24px);
}
.regatta-connection-warning {
  position: absolute;
  top: 0;
  right: 0;
  z-index: 3;
  padding: 6px 12px;
  border-radius: 999px;
  background: rgba(180, 83, 9, 0.24);
  border: 1px solid rgba(251, 191, 36, 0.45);
  color: #fde68a;
  font-size: 0.72em;
}
.regatta-viewport {
  min-height: min(74vh, 840px);
  border-radius: 24px;
  padding: clamp(18px, 3vw, 48px);
  background:
    radial-gradient(circle at 15% 0%, rgba(37, 99, 235, 0.22), transparent 55%),
    radial-gradient(circle at 90% 100%, rgba(14, 165, 233, 0.16), transparent 50%),
    linear-gradient(145deg, rgba(15, 23, 42, 0.96), rgba(2, 6, 23, 0.97));
  border: 1px solid rgba(148, 163, 184, 0.22);
  box-shadow: 0 24px 70px rgba(2, 6, 23, 0.35);
  display: flex;
  flex-direction: column;
}
.regatta-kicker {
  font-size: 0.75em;
  text-transform: uppercase;
  letter-spacing: 0.14em;
  color: #93c5fd;
  font-weight: 700;
}
.regatta-waiting {
  align-items: center;
  justify-content: center;
  text-align: center;
}
.waiting-card {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 0.8em;
}
.waiting-title {
  margin: 0;
  font-size: clamp(2.2rem, 5.2vw, 5rem);
  line-height: 1.02;
  color: #f8fafc;
}
.waiting-status {
  margin-top: 0.4em;
  font-size: clamp(1.5rem, 3vw, 3rem);
  font-weight: 800;
  color: #bfdbfe;
  animation: waiting-pulse 2.4s ease-in-out infinite;
}
.waiting-meta {
  color: #94a3b8;
  font-size: 0.95em;
}
.regatta-timer {
  align-items: stretch;
  justify-content: space-between;
}
.timer-header,
.results-header {
  display: flex;
  justify-content: space-between;
  align-items: flex-start;
  gap: 16px;
  width: 100%;
}
.round-title,
.results-title {
  margin: 0.2em 0 0;
  font-size: clamp(1.4rem, 2.6vw, 2.8rem);
  color: #f8fafc;
}
.status-badge {
  display: inline-flex;
  align-items: center;
  padding: 0.35em 0.85em;
  border-radius: 999px;
  border: 1px solid rgba(148, 163, 184, 0.35);
  font-size: 0.78em;
  font-weight: 700;
  white-space: nowrap;
}
.status-running {
  color: #bbf7d0;
  border-color: rgba(74, 222, 128, 0.5);
  background: rgba(22, 163, 74, 0.16);
}
.status-paused {
  color: #fde68a;
  border-color: rgba(251, 191, 36, 0.5);
  background: rgba(180, 83, 9, 0.18);
}
.status-checking {
  color: #fecaca;
  border-color: rgba(248, 113, 113, 0.5);
  background: rgba(185, 28, 28, 0.16);
}
.status-published {
  color: #c7d2fe;
  border-color: rgba(129, 140, 248, 0.5);
  background: rgba(67, 56, 202, 0.18);
}
.timer-center {
  flex: 1;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 0.5em;
  min-height: 38vh;
}
.timer-digits {
  font-size: clamp(5rem, 20vw, 18rem);
  font-weight: 800;
  letter-spacing: -0.04em;
  color: #f8fafc;
}
.pause-label {
  padding: 0.22em 0.9em;
  border-radius: 999px;
  background: rgba(251, 191, 36, 0.16);
  border: 1px solid rgba(251, 191, 36, 0.45);
  color: #fde68a;
  font-size: 1.15em;
  font-weight: 800;
  letter-spacing: 0.08em;
  text-transform: uppercase;
}
.time-out {
  font-size: clamp(2.4rem, 8vw, 8rem);
  font-weight: 800;
  color: #fca5a5;
  text-align: center;
  line-height: 1.05;
}
.timer-footer {
  display: flex;
  justify-content: space-between;
  gap: 12px;
  color: #94a3b8;
  font-size: 0.82em;
  width: 100%;
}
.regatta-results {
  gap: 1.1em;
}
.results-header-right {
  display: flex;
  align-items: center;
  gap: 10px;
}
.mode-switch-enter-active,
.mode-switch-leave-active {
  transition: opacity 0.32s ease, transform 0.32s cubic-bezier(0.22, 0.61, 0.36, 1);
}
.mode-switch-enter-from {
  opacity: 0;
  transform: translateY(18px) scale(0.985);
}
.mode-switch-leave-to {
  opacity: 0;
  transform: translateY(-12px) scale(0.99);
}
@keyframes waiting-pulse {
  0%,
  100% {
    opacity: 0.72;
  }
  50% {
    opacity: 1;
  }
}
@media (prefers-reduced-motion: reduce) {
  .waiting-status {
    animation: none;
  }
  .mode-switch-enter-active,
  .mode-switch-leave-active {
    transition: none;
  }
}
</style>
