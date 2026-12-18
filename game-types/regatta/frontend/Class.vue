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

const waitingTitle = computed(() => (view.value.finished ? 'Игра завершена' : 'Ожидание старта'));
</script>

<template>
  <div class="regatta-class">
    <div v-if="wsStatus === 'reconnecting' || wsStatus === 'disconnected'" class="regatta-connection-warning" role="status">
      Соединение с сервером восстанавливается…
    </div>

    <Transition name="mode-switch" mode="out-in">
      <section v-if="mode === 'waiting'" key="waiting" class="regatta-viewport regatta-waiting">
        <div class="waiting-card">
          <h1 class="waiting-title">{{ game?.name || 'Регата' }}</h1>
          <div class="waiting-status">{{ waitingTitle }}</div>
        </div>
      </section>

      <section v-else-if="mode === 'timer'" key="timer" class="regatta-viewport regatta-timer">
        <h1 class="round-title">Раунд {{ currentRound }} из {{ roundCount }}</h1>
        <div class="timer-center">
          <Transition name="timer-switch">
            <div v-if="expired" class="time-out" data-testid="regatta-time-out">Время вышло</div>
            <div v-else class="timer-display">
              <div class="timer-digits" :style="{ '--clock-length': timeText.length }" data-testid="regatta-timer">
                <AnimatedNumber :value="timeText" :aria-label="`До конца раунда ${timeText}`" />
              </div>
              <div v-if="paused" class="pause-label" data-testid="regatta-pause-label">Пауза</div>
            </div>
          </Transition>
        </div>
      </section>

      <section v-else key="table" class="regatta-viewport regatta-results">
        <h1 class="results-title">{{ view.all_published || view.finished ? 'Итоги' : 'Результаты' }}</h1>
        <ResultsTable :view="view" />
      </section>
    </Transition>
  </div>
</template>

<style scoped>
.regatta-class {
  min-height: calc(100dvh - 2 * var(--class-gutter));
  display: flex;
  flex-direction: column;
  gap: 6px;
  color: #f8fafc;
}
.regatta-connection-warning {
  align-self: end;
  padding: 4px 10px;
  border-radius: 6px;
  background: #3d2a14;
  color: #fde68a;
}
.regatta-viewport {
  flex: 1;
  display: flex;
  flex-direction: column;
  min-width: 0;
  overflow-wrap: anywhere;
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
  gap: 0.75rem;
}
.waiting-title {
  margin: 0;
  font-size: clamp(2rem, 7vw, 7rem);
  line-height: 1.1;
}
.waiting-status {
  font-size: clamp(1.5rem, 4vw, 4rem);
  font-weight: 800;
  color: #bfdbfe;
}
.regatta-timer {
  text-align: center;
  gap: 8px;
}
.round-title,
.results-title {
  margin: 0;
  font-size: clamp(1.5rem, 3.5vw, 3.25rem);
}
.timer-center {
  container-type: inline-size;
  flex: 1;
  display: grid;
  place-items: center;
}
.timer-center > * {
  /* Keep both states centered in the same cell during the crossfade. */
  grid-area: 1 / 1;
  min-width: 0;
  max-width: 100%;
}
.timer-display {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 8px;
}
.timer-digits {
  /* Each monospace slot occupies 0.64em; reserve room for every character. */
  --digit-width: 0.64em;
  max-width: 100%;
  font-family: var(--mono);
  font-size: min(47dvh, calc(150cqi / var(--clock-length)));
  font-weight: 800;
  line-height: 1;
}
.pause-label {
  padding: 0.22em 0.9em;
  border-radius: 999px;
  background: rgba(251, 191, 36, 0.16);
  border: 1px solid rgba(251, 191, 36, 0.45);
  color: #fde68a;
  font-size: clamp(1.25rem, 3.5vw, 3rem);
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
.regatta-results {
  gap: clamp(4px, 0.7vw, 10px);
}
.results-title {
  font-size: clamp(1.25rem, 4dvh, 2.5rem);
}
.mode-switch-enter-active,
.mode-switch-leave-active {
  transition: opacity 0.22s ease;
}
.mode-switch-enter-from,
.mode-switch-leave-to {
  opacity: 0;
}
.timer-switch-enter-active {
  transition: opacity 0.36s ease-out, transform 0.36s ease-out;
}
.timer-switch-leave-active {
  transition: opacity 0.22s ease-in, transform 0.22s ease-in;
}
.timer-switch-enter-from {
  opacity: 0;
  transform: translateY(12px);
}
.timer-switch-leave-to {
  opacity: 0;
  transform: translateY(-8px);
}
@media (prefers-reduced-motion: reduce) {
  .mode-switch-enter-active,
  .mode-switch-leave-active,
  .timer-switch-enter-active,
  .timer-switch-leave-active {
    transition: none;
  }
  .timer-switch-enter-from,
  .timer-switch-leave-to {
    transform: none;
  }
}
</style>
