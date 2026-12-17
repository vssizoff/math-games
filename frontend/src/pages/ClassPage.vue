<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue';
import { useRoute } from 'vue-router';
import { api, ApiError, errorMessage, type ClassView, type EventDTO } from '@/core/api';
import { GameSocket, getTabId, type ConnectionStatus, type ServerMessage } from '@/core/websocket/client';
import { getLocalGameType } from '@/core/game-types/registry';
import ConnectionStatusBadge from '@/shared/components/ConnectionStatus.vue';

const route = useRoute();
const gameId = computed(() => String(route.params.id || ''));

const loaded = ref(false);
const classView = ref<ClassView | null>(null);
const events = ref<EventDTO[]>([]);
const status = ref<ConnectionStatus>('connecting');
const error = ref('');
const notFound = ref(false);

const typeEntry = computed(() => (classView.value ? getLocalGameType(classView.value.game.type_id) : undefined));

let socket: GameSocket | null = null;
let refreshTimer: number | null = null;
let unmounted = false;
const seen = new Set<number>();

async function loadView() {
  if (!gameId.value) return;
  try {
    const res = await api.classView(gameId.value);
    classView.value = res;
    error.value = '';
    notFound.value = false;
  } catch (e) {
    if (e instanceof ApiError && e.status === 404) {
      notFound.value = true;
      error.value = e.message || 'Игра не найдена';
    } else {
      error.value = errorMessage(e);
    }
  } finally {
    loaded.value = true;
  }
}

function scheduleRefresh() {
  if (refreshTimer !== null) return;
  refreshTimer = window.setTimeout(() => {
    refreshTimer = null;
    void loadView();
  }, 60);
}

function onMessage(msg: ServerMessage) {
  if (msg.type !== 'event') return;
  const ev = msg.event;
  if (seen.has(ev.id)) return;
  seen.add(ev.id);
  events.value = [...events.value, ev].slice(-200);
  if (ev.event_type === 'game.finished') {
    scheduleRefresh();
    return;
  }
  if (classView.value && ev.revision > classView.value.revision) {
    scheduleRefresh();
  }
}

onMounted(async () => {
  await loadView();
  if (unmounted || notFound.value) return;
  socket = new GameSocket({
    gameId: gameId.value,
    role: 'class',
    tabId: getTabId(),
    onMessage,
    onStatus: (st) => {
      status.value = st;
    },
    onResync: () => {
      void loadView();
    },
  });
  socket.connect();
});

onBeforeUnmount(() => {
  unmounted = true;
  if (refreshTimer !== null) window.clearTimeout(refreshTimer);
  socket?.close();
});
</script>

<template>
  <div class="class-page">
    <div class="container">
      <div v-if="error && !classView" class="class-shell">
        <h1>{{ notFound ? 'Игра не найдена' : 'Не удалось загрузить игру' }}</h1>
        <div class="alert error" style="margin-bottom: 12px">{{ error }}</div>
        <RouterLink class="btn" to="/">К списку игр</RouterLink>
      </div>

      <div v-else-if="!loaded || !classView" class="class-shell muted">Загрузка игры…</div>

      <template v-else>
        <div v-if="classView.game.finished" class="alert info" style="margin-bottom: 16px">
          Игра завершена. Экран класса работает в режиме только для просмотра.
        </div>

        <div v-if="classView.unavailable" class="class-shell">
          <h1>{{ classView.game.name }}</h1>
          <div class="alert warning" style="margin-bottom: 12px">
            Игра временно недоступна: runtime не запущен или произошла ошибка. Ведущий может восстановить игру из панели управления.
          </div>
          <button class="btn" @click="loadView">Повторить</button>
        </div>

        <div v-else-if="!typeEntry" class="class-shell">
          <h1>{{ classView.game.name }}</h1>
          <div class="alert error">
            Тип игры «{{ classView.game.type_id }}» не поддерживается установленной версией фронтенда. Обратитесь к администратору.
          </div>
        </div>

        <div v-else-if="error" class="alert warning" style="margin-bottom: 12px">
          Не удалось обновить данные: {{ error }}
        </div>

        <component
          :is="typeEntry.Class"
          v-if="typeEntry"
          :key="classView.game.type_id"
          :game-id="classView.game.id"
          :game="classView.game"
          :view="classView.lua_view"
          :revision="classView.revision"
          :events="events"
          :ws-status="status"
          :server-time="classView.server_time"
        />

        <div v-if="typeEntry" class="row" style="margin-top: 22px; opacity: 0.75">
          <ConnectionStatusBadge :status="status" />
          <span class="small">Обновляется автоматически</span>
          <RouterLink to="/" class="small" style="margin-left: auto">Все игры</RouterLink>
        </div>
      </template>
    </div>
  </div>
</template>
