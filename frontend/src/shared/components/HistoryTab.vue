<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue';
import { api, errorMessage, type HistoryItem } from '@/core/api';
import { usePresenterContext } from '@/core/tabs/contracts';
import ConfirmDialog from './ConfirmDialog.vue';

const ctx = usePresenterContext();

const items = ref<HistoryItem[]>([]);
const loading = ref(false);
const error = ref('');
const presenterId = ref('');
const teamId = ref('');
const taskId = ref('');
const eventType = ref('');
const from = ref('');
const to = ref('');
const limit = ref(150);

const cancelTarget = ref<HistoryItem | null>(null);
const cancelReason = ref('');
const cancelling = ref(false);

const presenters = computed(() => ctx.presenters.value?.presenters || []);
const EVENT_TYPES = [
  'attempt.created',
  'attempt.cancelled',
  'score.updated',
  'round.started',
  'round.finished',
  'game.finished',
  'game.created',
  'game.initialized',
  'teams.count_changed',
  'task.created',
  'task.updated',
  'task.deleted',
  'group.created',
  'group.updated',
  'group.deleted',
];

function toRFC3339(local: string): string | undefined {
  if (!local) return undefined;
  const d = new Date(local);
  if (Number.isNaN(d.getTime())) return undefined;
  return d.toISOString();
}

async function load() {
  loading.value = true;
  error.value = '';
  try {
    const res = await api.history(ctx.gameId, {
      presenter_id: presenterId.value || undefined,
      team_id: teamId.value || undefined,
      task_id: taskId.value || undefined,
      event_type: eventType.value || undefined,
      from: toRFC3339(from.value),
      to: toRFC3339(to.value),
      limit: limit.value || undefined,
    });
    items.value = res.items;
  } catch (e) {
    error.value = errorMessage(e);
  } finally {
    loading.value = false;
  }
}

function resetFilters() {
  presenterId.value = '';
  teamId.value = '';
  taskId.value = '';
  eventType.value = '';
  from.value = '';
  to.value = '';
  limit.value = 150;
  void load();
}

let refreshTimer: number | null = null;
watch(
  () => ctx.events.value.length,
  () => {
    if (refreshTimer !== null) window.clearTimeout(refreshTimer);
    refreshTimer = window.setTimeout(() => void load(), 400);
  },
);

onMounted(() => {
  void ctx.refreshPresenters();
  void load();
});

function outcomeLabel(v: string): string {
  return v === 'failed' ? 'неудачная' : 'засчитано';
}

function actorName(a?: { display_name?: string; username?: string } | null): string {
  if (!a) return '—';
  return a.display_name || a.username || '—';
}

function openCancel(item: HistoryItem) {
  cancelTarget.value = item;
  cancelReason.value = '';
}

async function confirmCancel() {
  const item = cancelTarget.value;
  if (!item?.attempt) return;
  cancelling.value = true;
  error.value = '';
  try {
    await ctx.cancelAttempt(item.attempt.id, cancelReason.value.trim() || undefined);
    ctx.notify('success', 'Попытка отменена, баллы пересчитаны');
    cancelTarget.value = null;
    await load();
  } catch (e) {
    error.value = errorMessage(e);
  } finally {
    cancelling.value = false;
  }
}

function compactData(data: any): string {
  try {
    return JSON.stringify(data, null, 2);
  } catch {
    return String(data);
  }
}
</script>

<template>
  <div class="card">
    <div class="section-title">
      <div>
        <h2 style="margin: 0">История игры</h2>
        <div class="muted small">Попытки, отмены и события игры. Отмена попытки пересчитывает состояние через Lua on_attempt_cancelled.</div>
      </div>
      <button class="btn small" :disabled="loading" @click="load">Обновить</button>
    </div>

    <div v-if="error" class="alert error" style="margin-bottom: 12px">{{ error }}</div>

    <div class="filters">
      <label class="field">
        Ведущий
        <select v-model="presenterId" @change="load">
          <option value="">Все</option>
          <option v-for="p in presenters" :key="p.user_id" :value="p.user_id">{{ p.display_name || p.username }}</option>
        </select>
      </label>
      <label class="field">
        Команда
        <select v-model="teamId" @change="load">
          <option value="">Все</option>
          <option v-for="t in ctx.teams.value" :key="t.id" :value="t.id">Команда {{ t.number }}</option>
        </select>
      </label>
      <label class="field">
        Задача
        <select v-model="taskId" @change="load">
          <option value="">Все</option>
          <option v-for="t in ctx.tasks.value" :key="t.id" :value="t.id">{{ t.title }}</option>
        </select>
      </label>
      <label class="field">
        Тип события
        <select v-model="eventType" @change="load">
          <option value="">Все</option>
          <option v-for="et in EVENT_TYPES" :key="et" :value="et">{{ et }}</option>
        </select>
      </label>
      <label class="field">
        С
        <input v-model="from" type="datetime-local" @change="load" />
      </label>
      <label class="field">
        По
        <input v-model="to" type="datetime-local" @change="load" />
      </label>
      <label class="field">
        Лимит
        <input v-model.number="limit" type="number" min="1" max="300" @change="load" />
      </label>
    </div>
    <div class="row" style="margin-bottom: 14px">
      <button class="btn small" @click="resetFilters">Сбросить фильтры</button>
      <span class="muted small">Показано записей: {{ items.length }}</span>
    </div>

    <div v-if="loading && items.length === 0" class="muted">Загрузка…</div>
    <div v-else-if="items.length === 0" class="empty">Записей по выбранным фильтрам нет.</div>

    <div v-for="item in items" :key="item.key">
      <template v-if="item.kind === 'attempt' && item.attempt">
        <div class="history-item">
          <div class="meta">
            <span class="badge" :class="item.event_type === 'attempt.cancelled' ? 'danger' : item.attempt.outcome === 'failed' ? 'warning' : 'success'">
              {{ item.event_type === 'attempt.cancelled' ? 'отмена попытки' : outcomeLabel(item.attempt.outcome) }}
            </span>
            <span class="badge accent">Команда {{ item.attempt.team_number }}</span>
            <span>{{ item.attempt.task_title }}</span>
            <span class="mono">балл: {{ item.attempt.score }}</span>
            <span>{{ new Date(item.created_at).toLocaleString('ru-RU') }}</span>
            <span>· {{ actorName(item.actor) }}</span>
          </div>
          <div v-if="item.event_type === 'attempt.cancelled'" class="small muted">
            Отменена: {{ item.attempt.cancelled_at ? new Date(item.attempt.cancelled_at).toLocaleString('ru-RU') : '—' }}
            <span v-if="item.attempt.cancel_reason">· причина: {{ item.attempt.cancel_reason }}</span>
          </div>
          <div class="row between" style="margin-top: 6px">
            <details v-if="item.attempt.payload && Object.keys(item.attempt.payload).length > 0" class="json-details" style="flex: 1">
              <summary>payload попытки</summary>
              <pre class="json">{{ compactData(item.attempt.payload) }}</pre>
            </details>
            <span v-else class="muted small"></span>
            <button
              v-if="item.event_type === 'attempt.created' && !item.attempt.cancelled_at && !ctx.game.value?.finished"
              class="btn small danger"
              @click="openCancel(item)"
            >
              Отменить попытку
            </button>
          </div>
        </div>
      </template>
      <template v-else>
        <div class="history-item">
          <div class="meta">
            <span class="badge">{{ item.event_type }}</span>
            <span class="badge" :class="item.audience === 'public' ? 'success' : item.audience === 'internal' ? 'warning' : 'accent'">
              {{ item.audience }}
            </span>
            <span>{{ new Date(item.created_at).toLocaleString('ru-RU') }}</span>
            <span v-if="item.actor">· {{ actorName(item.actor) }}</span>
            <span v-if="item.seq !== undefined" class="mono">#{{ item.seq }}</span>
          </div>
          <details v-if="item.data" class="json-details">
            <summary>данные события</summary>
            <pre class="json">{{ compactData(item.data) }}</pre>
          </details>
        </div>
      </template>
    </div>

    <ConfirmDialog
      :open="!!cancelTarget"
      title="Отменить попытку?"
      confirm-label="Отменить попытку"
      danger
      :busy="cancelling"
      @confirm="confirmCancel"
      @cancel="cancelTarget = null"
    >
      <p v-if="cancelTarget?.attempt" style="margin-top: 0">
        Команда {{ cancelTarget.attempt.team_number }} · «{{ cancelTarget.attempt.task_title }}» · балл {{ cancelTarget.attempt.score }}
        ({{ outcomeLabel(cancelTarget.attempt.outcome) }}). Запись не удаляется, а получает статус отменённой; игра пересчитает баллы.
      </p>
      <label class="field">
        Причина отмены (необязательно)
        <input v-model="cancelReason" type="text" maxlength="500" :disabled="cancelling" />
      </label>
    </ConfirmDialog>
  </div>
</template>
