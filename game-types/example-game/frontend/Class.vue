<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import type { ConnectionStatus } from '@/core/websocket/client';
import type { EventDTO, GameDTO } from '@/core/api';

const props = defineProps<{
  gameId: string;
  game: GameDTO | null;
  view: any;
  revision: number;
  events: EventDTO[];
  wsStatus: ConnectionStatus;
}>();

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
  () => props.revision,
  () => {
    fetchedAt.value = Date.now();
  },
);

const view = computed<any>(() => props.view || {});
const phase = computed<string>(() => view.value.phase || 'idle');
const round = computed<number>(() => Number(view.value.round || 0));
const roundsTotal = computed<number>(() => Number(view.value.rounds_total || 1));
const deadline = computed<number>(() => Number(view.value.deadline_ms || 0));

const remainingMs = computed(() => {
  if (phase.value !== 'round') return 0;
  const serverNow = Number(view.value.now_ms || 0) + (now.value - fetchedAt.value);
  return Math.max(0, deadline.value - serverNow);
});
const remainingText = computed(() => {
  const total = Math.ceil(remainingMs.value / 1000);
  const m = Math.floor(total / 60);
  const s = total % 60;
  return `${m}:${String(s).padStart(2, '0')}`;
});

const scores = computed<any[]>(() => (Array.isArray(view.value.scores) ? view.value.scores : []));
const phaseLabel = computed(() => {
  switch (phase.value) {
    case 'round':
      return 'Раунд идёт';
    case 'finished':
      return 'Игра завершена';
    default:
      return 'Ожидание раунда';
  }
});
const lastEvents = computed(() => props.events.slice(-6).reverse());
</script>

<template>
  <div class="class-content">
    <div class="row between" style="margin-bottom: 18px">
      <div>
        <div class="phase-pill" style="opacity: 0.75">{{ game?.type_name || 'Игра' }}</div>
        <h1 style="margin: 4px 0 0">{{ game?.name || 'Игра' }}</h1>
      </div>
      <div class="row">
        <span class="badge" :class="phase === 'round' ? 'success' : phase === 'finished' ? 'accent' : ''">{{ phaseLabel }}</span>
        <span v-if="roundsTotal > 0" class="badge">Раунд {{ round }} / {{ roundsTotal }}</span>
      </div>
    </div>

    <div v-if="game?.finished" class="alert info" style="margin-bottom: 16px">
      Игра завершена. Экран доступен только для просмотра.
    </div>

    <div class="row" style="align-items: stretch; gap: 16px; margin-bottom: 20px">
      <div class="class-shell grow" style="min-width: 260px">
        <template v-if="phase === 'round'">
          <div style="opacity: 0.8; font-size: 0.9rem">До конца раунда</div>
          <div class="timer-big" style="color: #fff">{{ remainingText }}</div>
        </template>
        <template v-else-if="phase === 'finished'">
          <div style="opacity: 0.8; font-size: 0.9rem">Все раунды проведены</div>
          <div class="timer-big" style="color: #fff">Готово</div>
        </template>
        <template v-else>
          <div style="opacity: 0.8; font-size: 0.9rem">Текущий статус</div>
          <div class="timer-big" style="color: #fff">Ожидание</div>
        </template>
      </div>
      <div class="class-shell grow" style="min-width: 260px">
        <div style="opacity: 0.8; font-size: 0.9rem; margin-bottom: 6px">Последние события</div>
        <div v-if="lastEvents.length === 0" style="opacity: 0.65">Событий пока нет</div>
        <ul v-else style="margin: 0; padding-left: 18px">
          <li v-for="ev in lastEvents" :key="ev.id" style="margin-bottom: 3px">
            {{ ev.event_type }}
            <span v-if="ev.data?.round">· раунд {{ ev.data.round }}</span>
            <span v-if="ev.data?.team_number">· команда {{ ev.data.team_number }}</span>
          </li>
        </ul>
      </div>
    </div>

    <div class="score-grid">
      <div
        v-for="row in scores"
        :key="row.team_id"
        class="score-card"
        :class="{ inactive: row.active === false }"
        :style="phase === 'round' || phase === 'finished' ? 'background: rgba(255,255,255,0.92); color: #1c2233' : ''"
      >
        <div class="team-name">Команда {{ row.team_number }}</div>
        <div class="score-value">{{ row.score }}</div>
      </div>
    </div>
    <div v-if="scores.length === 0" class="empty" style="margin-top: 12px; border-color: rgba(255,255,255,0.25); color: rgba(255,255,255,0.7)">
      Команды ещё не добавлены
    </div>

    <div v-if="wsStatus !== 'connected'" class="alert warning" style="margin-top: 16px">
      Соединение с сервером восстанавливается…
    </div>
  </div>
</template>
