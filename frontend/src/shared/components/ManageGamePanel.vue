<script setup lang="ts">
import { computed, ref } from 'vue';
import { api, errorMessage } from '@/core/api';
import { usePresenterContext } from '@/core/tabs/contracts';
import ConfirmDialog from './ConfirmDialog.vue';

const ctx = usePresenterContext();

const error = ref('');
const busy = ref(false);
const teamCountInput = ref<number | null>(null);
const newGroupName = ref('');
const groupRenameId = ref<string | null>(null);
const groupRenameText = ref('');
const newTaskTitle = ref('');
const newTaskGroupId = ref('');
const taskRenameId = ref<string | null>(null);
const taskRenameText = ref('');
const deleteTaskTarget = ref<{ id: string; title: string } | null>(null);
const deleteGroupTarget = ref<{ id: string; name: string } | null>(null);

const finished = computed(() => !!ctx.game.value?.finished);
const activeCount = computed(() => (ctx.teams.value || []).filter((t) => t.active).length);
const teams = computed(() => ctx.teams.value || []);
const groups = computed(() => ctx.groups.value || []);
const tasks = computed(() => ctx.tasks.value || []);
const defaultGroupId = computed(() => groups.value.find((g) => g.is_default)?.id || groups.value[0]?.id || '');

function groupName(id: string): string {
  return groups.value.find((g) => g.id === id)?.name || '—';
}

function tasksOf(groupId: string) {
  return tasks.value.filter((t) => t.group_id === groupId);
}

function initTeamCount() {
  if (teamCountInput.value === null) teamCountInput.value = activeCount.value || 1;
}

initTeamCount();

async function run(fn: () => Promise<void>) {
  error.value = '';
  busy.value = true;
  try {
    await fn();
    await ctx.refreshData();
    await ctx.refreshView();
  } catch (e) {
    error.value = errorMessage(e);
  } finally {
    busy.value = false;
  }
}

async function applyTeamCount() {
  const count = Number(teamCountInput.value);
  if (!Number.isInteger(count) || count < 1 || count > 100) {
    error.value = 'Количество команд должно быть целым числом от 1 до 100';
    return;
  }
  await run(async () => {
    await api.setTeamCount(ctx.gameId, count);
    ctx.notify('success', `Команд: ${count}`);
  });
}

async function createGroup() {
  const name = newGroupName.value.trim();
  if (!name) return;
  await run(async () => {
    await api.createGroup(ctx.gameId, name);
    newGroupName.value = '';
  });
}

function startGroupRename(id: string, name: string) {
  groupRenameId.value = id;
  groupRenameText.value = name;
}

async function saveGroupRename(id: string) {
  const name = groupRenameText.value.trim();
  if (!name) return;
  await run(async () => {
    await api.renameGroup(ctx.gameId, id, name);
    groupRenameId.value = null;
  });
}

async function confirmDeleteGroup() {
  const g = deleteGroupTarget.value;
  if (!g) return;
  deleteGroupTarget.value = null;
  await run(async () => {
    await api.deleteGroup(ctx.gameId, g.id);
    ctx.notify('info', `Группа «${g.name}» удалена`);
  });
}

async function createTask() {
  const title = newTaskTitle.value.trim();
  if (!title) return;
  await run(async () => {
    await api.createTask(ctx.gameId, title, newTaskGroupId.value || defaultGroupId.value || undefined);
    newTaskTitle.value = '';
  });
}

function startTaskRename(id: string, title: string) {
  taskRenameId.value = id;
  taskRenameText.value = title;
}

async function saveTaskRename(id: string) {
  const title = taskRenameText.value.trim();
  if (!title) return;
  await run(async () => {
    await api.updateTask(ctx.gameId, id, { title });
    taskRenameId.value = null;
  });
}

async function moveTask(id: string, ev: Event) {
  const groupId = (ev.target as HTMLSelectElement).value;
  if (!groupId) return;
  await run(async () => {
    await api.updateTask(ctx.gameId, id, { group_id: groupId });
  });
}

async function confirmDeleteTask() {
  const t = deleteTaskTarget.value;
  if (!t) return;
  deleteTaskTarget.value = null;
  await run(async () => {
    await api.deleteTask(ctx.gameId, t.id);
    ctx.notify('info', `Задача «${t.title}» удалена`);
  });
}
</script>

<template>
  <div class="card">
    <div class="section-title">
      <div>
        <h2 style="margin: 0">Команды, группы и задачи</h2>
        <div class="muted small">Изменения проходят через Lua on_core_event; удаление задач и групп мягкое (история сохраняется).</div>
      </div>
      <button class="btn small" :disabled="busy" @click="ctx.refreshData()">Обновить</button>
    </div>

    <div v-if="finished" class="alert info" style="margin-bottom: 12px">Игра завершена — структура игры доступна только для просмотра.</div>
    <div v-if="error" class="alert error" style="margin-bottom: 12px">{{ error }}</div>

    <div class="stack">
      <div>
        <h3>Команды (активных: {{ activeCount }})</h3>
        <div class="row" style="margin-bottom: 8px">
          <label class="field" style="max-width: 180px">
            Количество команд
            <input v-model.number="teamCountInput" type="number" min="1" max="100" step="1" :disabled="busy || finished" />
          </label>
          <button class="btn" style="align-self: flex-end" :disabled="busy || finished" @click="applyTeamCount">Применить</button>
          <span class="muted small" style="align-self: flex-end">
            При уменьшении команды деактивируются без потери ID и истории; при увеличении возвращаются прежние ID.
          </span>
        </div>
        <div class="row">
          <span v-for="t in teams" :key="t.id" class="badge" :class="t.active ? 'success' : ''">
            Команда {{ t.number }}<span v-if="!t.active"> (неактивна)</span>
          </span>
          <span v-if="teams.length === 0" class="muted small">Команд нет</span>
        </div>
      </div>

      <hr style="border: none; border-top: 1px solid var(--border); width: 100%" />

      <div>
        <h3>Группы задач</h3>
        <div class="row" style="margin-bottom: 8px">
          <input v-model="newGroupName" type="text" placeholder="Название новой группы" style="max-width: 280px" :disabled="busy || finished" />
          <button class="btn" :disabled="busy || finished || !newGroupName.trim()" @click="createGroup">Добавить группу</button>
        </div>
        <div v-for="g in groups" :key="g.id" class="history-item" style="display: flex; align-items: center; gap: 8px; flex-wrap: wrap">
          <template v-if="groupRenameId === g.id">
            <input v-model="groupRenameText" type="text" style="max-width: 240px" :disabled="busy" />
            <button class="btn small primary" :disabled="busy || !groupRenameText.trim()" @click="saveGroupRename(g.id)">Сохранить</button>
            <button class="btn small" @click="groupRenameId = null">Отмена</button>
          </template>
          <template v-else>
            <strong>{{ g.name }}</strong>
            <span v-if="g.is_default" class="badge">по умолчанию</span>
            <span class="muted small">задач: {{ tasksOf(g.id).length }}</span>
            <span class="grow"></span>
            <button class="btn small" :disabled="busy || finished" @click="startGroupRename(g.id, g.name)">Переименовать</button>
            <button v-if="!g.is_default" class="btn small danger" :disabled="busy || finished" @click="deleteGroupTarget = { id: g.id, name: g.name }">Удалить</button>
          </template>
        </div>
      </div>

      <hr style="border: none; border-top: 1px solid var(--border); width: 100%" />

      <div>
        <h3>Задачи</h3>
        <div class="row" style="margin-bottom: 10px">
          <input v-model="newTaskTitle" type="text" placeholder="Название новой задачи" style="max-width: 320px; flex: 1" :disabled="busy || finished" />
          <select v-model="newTaskGroupId" style="max-width: 220px" :disabled="busy || finished">
            <option value="">Группа по умолчанию</option>
            <option v-for="g in groups" :key="g.id" :value="g.id">{{ g.name }}</option>
          </select>
          <button class="btn primary" :disabled="busy || finished || !newTaskTitle.trim()" @click="createTask">Добавить задачу</button>
        </div>

        <div v-if="tasks.length === 0" class="empty">Задач пока нет — добавьте первую задачу.</div>
        <div v-for="g in groups" :key="'tasks-' + g.id">
          <template v-if="tasksOf(g.id).length > 0">
            <div class="muted small" style="margin: 8px 0 4px; font-weight: 600">{{ g.name }}</div>
            <div v-for="t in tasksOf(g.id)" :key="t.id" class="history-item" style="display: flex; align-items: center; gap: 8px; flex-wrap: wrap">
              <template v-if="taskRenameId === t.id">
                <input v-model="taskRenameText" type="text" style="max-width: 320px; flex: 1" :disabled="busy" />
                <button class="btn small primary" :disabled="busy || !taskRenameText.trim()" @click="saveTaskRename(t.id)">Сохранить</button>
                <button class="btn small" @click="taskRenameId = null">Отмена</button>
              </template>
              <template v-else>
                <span class="grow break">{{ t.title }}</span>
                <select :value="t.group_id" style="max-width: 190px" :disabled="busy || finished" @change="moveTask(t.id, $event)">
                  <option v-for="g2 in groups" :key="g2.id" :value="g2.id">{{ g2.name }}</option>
                </select>
                <button class="btn small" :disabled="busy || finished" @click="startTaskRename(t.id, t.title)">Переименовать</button>
                <button class="btn small danger" :disabled="busy || finished" @click="deleteTaskTarget = { id: t.id, title: t.title }">Удалить</button>
              </template>
            </div>
          </template>
        </div>
      </div>
    </div>

    <ConfirmDialog
      :open="!!deleteTaskTarget"
      title="Удалить задачу?"
      :message="deleteTaskTarget ? `Задача «${deleteTaskTarget.title}» будет скрыта (мягкое удаление). История попыток сохранится, существующие материалы останутся в базе.` : ''"
      confirm-label="Удалить задачу"
      danger
      :busy="busy"
      @confirm="confirmDeleteTask"
      @cancel="deleteTaskTarget = null"
    />
    <ConfirmDialog
      :open="!!deleteGroupTarget"
      title="Удалить группу?"
      :message="deleteGroupTarget ? `Группа «${deleteGroupTarget.name}» будет удалена. Задачи из неё будут перенесены в группу по умолчанию.` : ''"
      confirm-label="Удалить группу"
      danger
      :busy="busy"
      @confirm="confirmDeleteGroup"
      @cancel="deleteGroupTarget = null"
    />
  </div>
</template>
