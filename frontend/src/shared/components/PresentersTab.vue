<script setup lang="ts">
import { computed, onMounted, ref } from 'vue';
import { api, errorMessage } from '@/core/api';
import { usePresenterContext } from '@/core/tabs/contracts';
import ConfirmDialog from './ConfirmDialog.vue';

const ctx = usePresenterContext();
const error = ref('');
const busy = ref<string | null>(null);
const removeTarget = ref<{ userId: string; name: string } | null>(null);

const presenters = computed(() => ctx.presenters.value?.presenters || []);
const requests = computed(() => (ctx.presenters.value?.requests || []).filter((r) => r.status === 'pending'));

function tabsFor(userId: string) {
  return ctx.presenceTabs.value.filter((t) => t.user_id === userId);
}

async function load() {
  error.value = '';
  try {
    await ctx.refreshPresenters();
  } catch (e) {
    error.value = errorMessage(e);
  }
}

onMounted(() => {
  void load();
});

async function approve(requestId: string) {
  busy.value = requestId;
  error.value = '';
  try {
    await api.approveRequest(ctx.gameId, requestId);
    ctx.notify('success', 'Заявка одобрена');
    await load();
  } catch (e) {
    error.value = errorMessage(e);
  } finally {
    busy.value = null;
  }
}

async function reject(requestId: string) {
  busy.value = requestId;
  error.value = '';
  try {
    await api.rejectRequest(ctx.gameId, requestId);
    ctx.notify('info', 'Заявка отклонена');
    await load();
  } catch (e) {
    error.value = errorMessage(e);
  } finally {
    busy.value = null;
  }
}

async function confirmRemove() {
  const t = removeTarget.value;
  if (!t) return;
  busy.value = t.userId;
  error.value = '';
  try {
    await api.removePresenter(ctx.gameId, t.userId);
    ctx.notify('success', `Ведущий ${t.name} удалён`);
    removeTarget.value = null;
    await load();
  } catch (e) {
    error.value = errorMessage(e);
  } finally {
    busy.value = null;
  }
}

function locksSummary(): number {
  return ctx.locks.value.length;
}
</script>

<template>
  <div class="stack">
    <div class="card">
      <div class="section-title">
        <div>
          <h2 style="margin: 0">Ведущие игры</h2>
          <div class="muted small">Создатель игры может одобрять заявки на доступ и удалять других ведущих.</div>
        </div>
        <button class="btn small" @click="load">Обновить</button>
      </div>
      <div v-if="error" class="alert error" style="margin-bottom: 12px">{{ error }}</div>

      <h3>Входящие заявки ({{ requests.length }})</h3>
      <div v-if="requests.length === 0" class="muted small" style="margin-bottom: 14px">Новых заявок нет.</div>
      <div v-for="r in requests" :key="r.id" class="history-item" style="margin-bottom: 8px">
        <div class="row between">
          <div>
            <strong>{{ r.display_name || r.username || 'Пользователь' }}</strong>
            <span v-if="r.username" class="muted small"> @{{ r.username }}</span>
            <div class="muted small">{{ new Date(r.created_at).toLocaleString('ru-RU') }}</div>
          </div>
          <div class="row">
            <button class="btn small primary" :disabled="busy === r.id" @click="approve(r.id)">Одобрить</button>
            <button class="btn small" :disabled="busy === r.id" @click="reject(r.id)">Отклонить</button>
          </div>
        </div>
      </div>

      <h3 style="margin-top: 18px">Текущие ведущие</h3>
      <div class="table-wrap">
        <table class="table">
          <thead>
            <tr>
              <th>Пользователь</th>
              <th>Роль</th>
              <th>Активные вкладки</th>
              <th></th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="p in presenters" :key="p.user_id">
              <td>
                <strong>{{ p.display_name || p.username }}</strong>
                <span class="muted small"> @{{ p.username }}</span>
              </td>
              <td>
                <span class="badge" :class="p.is_creator ? 'accent' : ''">{{ p.is_creator ? 'создатель' : 'ведущий' }}</span>
              </td>
              <td>
                <template v-if="tabsFor(p.user_id).length > 0">
                  <span v-for="t in tabsFor(p.user_id)" :key="t.tab_id" class="badge success" style="margin-right: 4px">
                    {{ t.tab_id }} · {{ ctx.tabId === t.tab_id ? 'эта вкладка' : new Date(t.connected_at).toLocaleTimeString('ru-RU') }}
                  </span>
                </template>
                <span v-else class="muted small">нет подключений</span>
              </td>
              <td style="text-align: right">
                <button
                  v-if="!p.is_creator"
                  class="btn small danger"
                  :disabled="busy === p.user_id"
                  @click="removeTarget = { userId: p.user_id, name: p.display_name || p.username }"
                >
                  Удалить
                </button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <div class="card tight">
      <div class="section-title" style="margin-bottom: 6px">
        <h3 style="margin: 0">Блокировки оценивания ({{ locksSummary() }})</h3>
      </div>
      <div v-if="ctx.locks.value.length === 0" class="muted small">Активных блокировок нет.</div>
      <div v-else class="table-wrap">
        <table class="table">
          <thead>
            <tr>
              <th>Задача</th>
              <th>Команда</th>
              <th>Ведущий</th>
              <th>Вкладка</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="l in ctx.locks.value" :key="l.task_id + ':' + l.team_id">
              <td>{{ (ctx.tasks.value || []).find((t) => t.id === l.task_id)?.title || l.task_id }}</td>
              <td>{{ (ctx.teams.value || []).find((t) => t.id === l.team_id)?.number ?? l.team_id }}</td>
              <td>{{ l.display_name || l.username }}</td>
              <td class="mono">{{ l.tab_id }}</td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <ConfirmDialog
      :open="!!removeTarget"
      title="Удалить ведущего?"
      :message="removeTarget ? `Пользователь ${removeTarget.name} потеряет доступ к управлению игрой, его вкладки будут отключены.` : ''"
      confirm-label="Удалить"
      danger
      :busy="!!busy"
      @confirm="confirmRemove"
      @cancel="removeTarget = null"
    />
  </div>
</template>
