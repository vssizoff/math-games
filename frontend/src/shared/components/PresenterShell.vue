<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, provide, ref, shallowRef, watch } from 'vue';
import {
  api,
  ApiError,
  errorMessage,
  type AttemptDTO,
  type CurrentUserInfo,
  type EventDTO,
  type GameDTO,
  type GroupDTO,
  type LockInfo,
  type PresentersResult,
  type TabPresence,
  type TaskDTO,
  type TeamDTO,
} from '@/core/api';
import {
  PRESENTER_CONTEXT_KEY,
  type CreateAttemptPayload,
  type PresenterContext,
  type ToastNotice,
} from '@/core/tabs/contracts';
import { GameSocket, getTabId, type ConnectionStatus, type ServerMessage } from '@/core/websocket/client';
import { getLocalGameType, resolveTabs, type ResolvedTab } from '@/core/game-types/registry';
import type { GameTypeEntry } from '@/core/game-types/types';
import ConnectionStatusBadge from './ConnectionStatus.vue';
import ConfirmDialog from './ConfirmDialog.vue';
import HistoryTab from './HistoryTab.vue';
import PresentersTab from './PresentersTab.vue';
import SettingsTab from './SettingsTab.vue';
import StateTab from './StateTab.vue';
import ManageGamePanel from './ManageGamePanel.vue';
import UniversalScoringDialog from './UniversalScoringDialog.vue';

const props = defineProps<{ gameId: string }>();

const tabId = getTabId();
const socket = shallowRef<GameSocket | null>(null);

const game = ref<GameDTO | null>(null);
const view = ref<any>(null);
const revision = ref(0);
const runtimeError = ref<string | null>(null);
const currentUser = ref<CurrentUserInfo | null>(null);
const teams = ref<TeamDTO[]>([]);
const groups = ref<GroupDTO[]>([]);
const tasks = ref<TaskDTO[]>([]);
const presenters = ref<PresentersResult | null>(null);
const events = ref<EventDTO[]>([]);
const locks = ref<LockInfo[]>([]);
const presenceTabs = ref<TabPresence[]>([]);
const connection = ref<ConnectionStatus>('connecting');

const revokeError = ref('');
const loadError = ref('');
const revoked = ref(false);
const activeTab = ref('game');
const scoringOpen = ref(false);
const finishConfirm = ref(false);
const finishing = ref(false);
const copiedLink = ref(false);
const toasts = ref<ToastNotice[]>([]);
let toastSeq = 0;

const typeEntry = computed<GameTypeEntry | undefined>(() => (game.value ? getLocalGameType(game.value.type_id) : undefined));
const tabs = computed<ResolvedTab[]>(() => (typeEntry.value ? resolveTabs(typeEntry.value) : []));
const currentTab = computed<ResolvedTab | null>(() => tabs.value.find((t) => t.id === activeTab.value) || tabs.value[0] || null);
const classUrl = computed(() => `${window.location.origin}/game/${props.gameId}/class`);

function notify(kind: ToastNotice['kind'], message: string) {
  const id = ++toastSeq;
  toasts.value.push({ id, kind, message });
  window.setTimeout(() => {
    toasts.value = toasts.value.filter((t) => t.id !== id);
  }, 4200);
}

function genId(): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') return crypto.randomUUID();
  return 'a-' + Date.now().toString(16) + '-' + Math.random().toString(16).slice(2);
}

function handleApiError(e: unknown): void {
  if (e instanceof ApiError && (e.status === 403 || e.status === 401)) {
    revoked.value = true;
    revokeError.value = e.message;
    socket.value?.close();
    return;
  }
  loadError.value = errorMessage(e);
}

async function refreshView(): Promise<void> {
  try {
    const res = await api.presenterView(props.gameId);
    game.value = res.game;
    revision.value = res.revision;
    view.value = res.lua_view;
    runtimeError.value = res.runtime_error;
    currentUser.value = res.current_user;
    loadError.value = '';
  } catch (e) {
    handleApiError(e);
  }
}

async function refreshData(): Promise<void> {
  try {
    const [tasksRes, teamsRes] = await Promise.all([api.listTasks(props.gameId), api.listTeams(props.gameId)]);
    groups.value = tasksRes.groups;
    tasks.value = tasksRes.tasks;
    teams.value = teamsRes.teams;
  } catch (e) {
    handleApiError(e);
  }
}

async function refreshPresenters(): Promise<void> {
  try {
    presenters.value = await api.listPresenters(props.gameId);
  } catch (e) {
    handleApiError(e);
  }
}

async function runAction(type: string, payload: Record<string, any> = {}): Promise<any> {
  try {
    const res = await api.runAction(props.gameId, { type, payload, action_id: genId() });
    await refreshView();
    return res;
  } catch (e) {
    if (e instanceof ApiError && (e.status === 403 || e.status === 401)) {
      handleApiError(e);
    }
    throw e;
  }
}

async function createAttempt(payload: CreateAttemptPayload): Promise<AttemptDTO> {
  const res = await api.createAttempt(props.gameId, {
    team_id: payload.team_id,
    task_id: payload.task_id,
    score: payload.score,
    outcome: payload.outcome,
    payload: payload.payload,
    action_id: payload.action_id || genId(),
  });
  await refreshView();
  return res.attempt;
}

async function cancelAttempt(attemptId: string, reason?: string): Promise<AttemptDTO> {
  const res = await api.cancelAttempt(props.gameId, attemptId, { reason, action_id: genId() });
  await refreshView();
  return res.attempt;
}

async function acquireLock(taskId: string, teamId: string) {
  if (!socket.value) {
    return { ok: false, task_id: taskId, team_id: teamId, error: 'disconnected' as const };
  }
  return socket.value.requestLock(taskId, teamId);
}

function releaseLock(taskId: string, teamId: string): void {
  socket.value?.releaseLock(taskId, teamId);
}

const ctx: PresenterContext = {
  gameId: props.gameId,
  tabId,
  socket: null,
  game,
  view,
  revision,
  runtimeError,
  currentUser,
  teams,
  groups,
  tasks,
  presenters,
  events,
  locks,
  presenceTabs,
  connection,
  refreshView,
  refreshData,
  refreshPresenters,
  runAction,
  createAttempt,
  cancelAttempt,
  acquireLock,
  releaseLock,
  notify,
};
// Expose the live socket through the context without losing reactivity for consumers.
Object.defineProperty(ctx, 'socket', {
  get: () => socket.value,
  enumerable: true,
});
provide(PRESENTER_CONTEXT_KEY, ctx);

// ---- realtime plumbing ----
const seenEventIds = new Set<number>();
let refreshTimer: number | null = null;
let dataTimer: number | null = null;
let presentersTimer: number | null = null;

function scheduleRefresh() {
  if (refreshTimer !== null) return;
  refreshTimer = window.setTimeout(() => {
    refreshTimer = null;
    void refreshView();
  }, 60);
}
function scheduleDataRefresh() {
  if (dataTimer !== null) return;
  dataTimer = window.setTimeout(() => {
    dataTimer = null;
    void refreshData();
  }, 80);
}
function schedulePresentersRefresh() {
  if (presentersTimer !== null) return;
  presentersTimer = window.setTimeout(() => {
    presentersTimer = null;
    void refreshPresenters();
  }, 120);
}

function onEvent(ev: EventDTO) {
  if (seenEventIds.has(ev.id)) return;
  seenEventIds.add(ev.id);
  events.value = [...events.value, ev].slice(-300);
  if (ev.revision > revision.value) scheduleRefresh();
  if (
    ev.kind === 'core' &&
    (ev.event_type.startsWith('team') || ev.event_type.startsWith('task') || ev.event_type.startsWith('group') || ev.event_type === 'game.finished')
  ) {
    scheduleDataRefresh();
  }
  if (ev.event_type.startsWith('presenter')) schedulePresentersRefresh();
}

function onMessage(msg: ServerMessage) {
  switch (msg.type) {
    case 'event':
      onEvent(msg.event);
      break;
    case 'presence':
      presenceTabs.value = msg.tabs || [];
      break;
    case 'locks':
      locks.value = msg.locks || [];
      break;
    case 'error':
      console.warn('ws error:', msg.code, msg.message);
      break;
    default:
      break;
  }
}

function onResync() {
  void refreshView();
  void refreshData();
  void refreshPresenters();
}

watch(tabs, (list) => {
  if (list.length > 0 && !list.some((t) => t.id === activeTab.value)) {
    activeTab.value = list[0].id;
  }
});

onMounted(async () => {
  await refreshView();
  if (revoked.value) return;
  void Promise.all([refreshData(), refreshPresenters()]);
  const s = new GameSocket({
    gameId: props.gameId,
    role: 'presenter',
    tabId,
    onMessage,
    onStatus: (st) => {
      connection.value = st;
    },
    onResync,
  });
  socket.value = s;
  s.connect();
});

onBeforeUnmount(() => {
  if (refreshTimer !== null) window.clearTimeout(refreshTimer);
  if (dataTimer !== null) window.clearTimeout(dataTimer);
  if (presentersTimer !== null) window.clearTimeout(presentersTimer);
  socket.value?.close();
});

async function copyClassLink() {
  try {
    await navigator.clipboard.writeText(classUrl.value);
    copiedLink.value = true;
    window.setTimeout(() => (copiedLink.value = false), 1800);
  } catch {
    notify('info', classUrl.value);
  }
}

async function confirmFinish() {
  finishing.value = true;
  try {
    await api.finishGame(props.gameId);
    finishConfirm.value = false;
    notify('success', 'Игра завершена');
    await refreshView();
    await refreshData();
  } catch (e) {
    notify('error', errorMessage(e));
  } finally {
    finishing.value = false;
  }
}
</script>

<template>
  <div class="container page">
    <div v-if="revoked" class="card">
      <h2>Доступ к игре потерян</h2>
      <div class="alert error" style="margin-bottom: 12px">{{ revokeError || 'У вас больше нет прав ведущего этой игры.' }}</div>
      <RouterLink class="btn primary" to="/">К списку игр</RouterLink>
    </div>

    <div v-else-if="loadError && !game" class="card">
      <h2>Не удалось загрузить игру</h2>
      <div class="alert error" style="margin-bottom: 12px">{{ loadError }}</div>
      <RouterLink class="btn" to="/">К списку игр</RouterLink>
    </div>

    <template v-else>
      <div class="presenter-header">
        <div class="row between presenter-header-top">
          <div class="presenter-title">
            <h1>{{ game?.name || 'Загрузка…' }}</h1>
            <span v-if="game" class="badge">{{ game.type_name || game.type_id }}</span>
            <span v-if="game?.finished" class="badge accent">завершена</span>
            <span v-if="game" class="badge">ревизия {{ revision }}</span>
          </div>
          <div class="row presenter-actions">
            <ConnectionStatusBadge :status="connection" />
            <RouterLink class="btn small" :to="`/game/${gameId}/class`" target="_blank">Экран класса ↗</RouterLink>
            <button class="btn small" @click="copyClassLink">{{ copiedLink ? 'Ссылка скопирована' : 'Копировать ссылку' }}</button>
            <button
              v-if="game && !game.finished"
              class="btn small danger"
              :disabled="finishing"
              @click="finishConfirm = true"
            >
              Завершить игру
            </button>
          </div>
        </div>

        <div class="row presenter-meta" style="margin-top: 8px">
          <span class="muted small">Ведущий: {{ currentUser?.display_name || currentUser?.username || '—' }}</span>
          <span v-if="currentUser?.is_creator" class="badge">создатель</span>
          <span class="muted small">Ссылка для класса: <span class="mono break">{{ classUrl }}</span></span>
        </div>

        <div class="tabs">
          <button
            v-for="t in tabs"
            :key="t.id"
            class="tab-btn"
            :class="{ active: activeTab === (currentTab?.id || 'game') && activeTab === t.id }"
            @click="activeTab = t.id"
          >
            {{ t.title }}
          </button>
        </div>
      </div>

      <div v-if="!typeEntry && game" class="alert error" style="margin-bottom: 14px">
        Тип игры «{{ game.type_id }}» зарегистрирован на сервере, но отсутствует во фронтенд-сборке. Обновите frontend или включите тип в сборку.
      </div>

      <template v-if="typeEntry">
        <div v-if="game && game.scoring_mode === 'universal'" class="card tight" style="margin-bottom: 14px">
          <div class="row between">
            <div>
              <strong>Универсальное оценивание</strong>
              <div class="muted small">Попытка: команда + задача, абсолютный балл, scored/failed, блокировка пары и материалы.</div>
            </div>
            <div class="row">
              <button class="btn primary" :disabled="!!game.finished" @click="scoringOpen = true">Оценивание (попытка)</button>
            </div>
          </div>
        </div>
        <div v-else-if="game && game.scoring_mode === 'custom'" class="alert info" style="margin-bottom: 14px">
          Для этого типа игры используется собственный интерфейс оценивания (scoring_mode = custom).
        </div>

        <div v-if="loadError" class="alert error" style="margin-bottom: 14px">{{ loadError }}</div>

        <template v-if="currentTab">
          <!-- Custom / replaced default tab components -->
          <component :is="currentTab.component" v-if="currentTab.component" :key="'custom-' + gameId + '-' + currentTab.id" />

          <!-- Built-in tabs -->
          <template v-else-if="currentTab.id === 'game'">
            <div class="stack">
              <component :is="typeEntry.Presenter" :key="'presenter-' + gameId" />
              <ManageGamePanel />
            </div>
          </template>
          <HistoryTab v-else-if="currentTab.id === 'history'" />
          <PresentersTab v-else-if="currentTab.id === 'presenters'" />
          <SettingsTab v-else-if="currentTab.id === 'settings'" :settings-component="typeEntry.Settings" />
          <StateTab v-else-if="currentTab.id === 'state'" />
        </template>
      </template>

      <UniversalScoringDialog :open="scoringOpen" @close="scoringOpen = false" />

      <ConfirmDialog
        :open="finishConfirm"
        title="Завершить игру?"
        message="Игра станет доступна только для просмотра: попытки, задачи и настройки нельзя будет изменять. Действие вызовет on_core_event(game.finished)."
        confirm-label="Завершить игру"
        danger
        :busy="finishing"
        @confirm="confirmFinish"
        @cancel="finishConfirm = false"
      />
    </template>

    <div class="toasts">
      <div v-for="t in toasts" :key="t.id" class="toast" :class="t.kind">{{ t.message }}</div>
    </div>
  </div>
</template>
