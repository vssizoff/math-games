<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import { usePresenterContext } from '@/core/tabs/contracts';
import { errorMessage } from '@/core/api';
import type { LockInfo } from '@/core/api';
import MaterialsDialog from './MaterialsDialog.vue';

const props = defineProps<{ open: boolean }>();
const emit = defineEmits<{ (e: 'close'): void }>();

const ctx = usePresenterContext();

const teamId = ref('');
const taskId = ref('');
const score = ref<number | null>(null);
const outcome = ref<'scored' | 'failed'>('scored');
const payloadText = ref('');
const payloadOpen = ref(false);
const submitting = ref(false);
const error = ref('');
const actionId = ref<string>(genId());
const lastCreatedId = ref<string | null>(null);

const lockStatus = ref<'none' | 'acquiring' | 'held' | 'conflict' | 'error'>('none');
const lockHolder = ref<LockInfo | null>(null);
const lockError = ref('');
let lockToken = 0;
let heldKey: string | null = null;

const materialsOpen = ref(false);

function genId(): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') return crypto.randomUUID();
  return 'a-' + Date.now().toString(16) + '-' + Math.random().toString(16).slice(2);
}

const activeTeams = computed(() => ctx.teams.value.filter((t) => t.active));
const tasksByGroup = computed(() => {
  const groups = ctx.groups.value || [];
  const tasks = ctx.tasks.value || [];
  return groups
    .map((g) => ({ group: g, tasks: tasks.filter((t) => t.group_id === g.id) }))
    .filter((x) => x.tasks.length > 0);
});
const selectedTeam = computed(() => activeTeams.value.find((t) => t.id === teamId.value) || null);
const selectedTask = computed(() => (ctx.tasks.value || []).find((t) => t.id === taskId.value) || null);
const quickScores = computed<number[]>(() => ctx.game.value?.quick_scores || []);
const allowFailed = computed<boolean>(() => ctx.game.value?.allow_failed !== false);
const gameFinished = computed<boolean>(() => !!ctx.game.value?.finished);
const canSubmit = computed(
  () => !submitting.value && !gameFinished.value && lockStatus.value === 'held' && !!teamId.value && !!taskId.value,
);
const lockKey = computed(() => (teamId.value && taskId.value ? `${taskId.value}:${teamId.value}` : ''));

async function acquireCurrent() {
  const token = ++lockToken;
  const key = lockKey.value;
  if (!key) {
    lockStatus.value = 'none';
    lockHolder.value = null;
    return;
  }
  if (heldKey === key) {
    lockStatus.value = 'held';
    return;
  }
  lockStatus.value = 'acquiring';
  lockHolder.value = null;
  lockError.value = '';
  const res = await ctx.acquireLock(taskId.value, teamId.value);
  if (token !== lockToken || key !== lockKey.value) {
    // Selection changed while waiting; release the stale lock if it was granted to us.
    if (res.ok) ctx.releaseLock(taskId.value, teamId.value);
    return;
  }
  if (res.ok) {
    heldKey = key;
    lockStatus.value = 'held';
  } else if (res.holder) {
    lockStatus.value = 'conflict';
    lockHolder.value = res.holder;
  } else {
    lockStatus.value = 'error';
    lockHolder.value = null;
    lockError.value = res.error || 'Не удалось захватить блокировку';
  }
}

function currentTarget(): { task: string; team: string } | null {
  if (!taskId.value || !teamId.value) return null;
  return { task: taskId.value, team: teamId.value };
}

function releaseHeld() {
  const target = currentTarget();
  if (target && heldKey === `${target.task}:${target.team}`) {
    ctx.releaseLock(target.task, target.team);
  }
  if (heldKey) {
    const [t, tm] = heldKey.split(':');
    if (t && tm && !(target && target.task === t && target.team === tm)) {
      ctx.releaseLock(t, tm);
    }
  }
  heldKey = null;
  lockStatus.value = 'none';
  lockHolder.value = null;
}

async function onSelectionChanged() {
  const target = currentTarget();
  const newKey = target ? `${target.task}:${target.team}` : '';
  if (heldKey && heldKey !== newKey) {
    const [t, tm] = heldKey.split(':');
    if (t && tm) ctx.releaseLock(t, tm);
    heldKey = null;
  }
  await acquireCurrent();
}

watch(taskId, () => void onSelectionChanged());
watch(teamId, () => void onSelectionChanged());

watch(
  () => props.open,
  (open) => {
    if (open) {
      error.value = '';
      lastCreatedId.value = null;
      void ctx.refreshData();
      if (taskId.value && teamId.value) void acquireCurrent();
    } else {
      lockToken++;
      releaseHeld();
      materialsOpen.value = false;
    }
  },
);

// Keep the panel consistent if the selected team becomes inactive or the task is deleted.
watch(activeTeams, (teams) => {
  if (teamId.value && !teams.some((t) => t.id === teamId.value)) teamId.value = '';
});
watch(
  () => ctx.tasks.value,
  (tasks) => {
    if (taskId.value && !tasks.some((t) => t.id === taskId.value)) taskId.value = '';
  },
);

function applyQuick(v: number) {
  score.value = v;
}

async function submit() {
  error.value = '';
  if (!teamId.value || !taskId.value) {
    error.value = 'Выберите команду и задачу';
    return;
  }
  if (lockStatus.value !== 'held') {
    error.value = 'Сначала захватите блокировку пары «задача + команда»';
    return;
  }
  let s = score.value;
  if (outcome.value === 'failed' && (s === null || Number.isNaN(Number(s)))) s = 0;
  if (s === null || !Number.isFinite(Number(s))) {
    error.value = 'Введите корректный балл';
    return;
  }
  let payload: any = undefined;
  if (payloadText.value.trim()) {
    try {
      payload = JSON.parse(payloadText.value);
    } catch {
      error.value = 'payload должен быть корректным JSON';
      return;
    }
  }
  if (gameFinished.value) {
    error.value = 'Игра завершена';
    return;
  }
  submitting.value = true;
  try {
    const created = await ctx.createAttempt({
      team_id: teamId.value,
      task_id: taskId.value,
      score: Number(s),
      outcome: outcome.value,
      payload,
      action_id: actionId.value,
    });
    lastCreatedId.value = created.id;
    ctx.notify('success', `Попытка команды №${created.team_number} сохранена`);
    actionId.value = genId();
    score.value = null;
    payloadText.value = '';
    payloadOpen.value = false;
    // Release lock after a successful entry so other presenters can score the pair.
    const target = currentTarget();
    if (target) {
      ctx.releaseLock(target.task, target.team);
      if (heldKey === `${target.task}:${target.team}`) heldKey = null;
    }
    lockToken++;
    await acquireCurrent();
  } catch (e) {
    error.value = errorMessage(e);
  } finally {
    submitting.value = false;
  }
}

function close() {
  emit('close');
}

const materialTargetType = computed<'game' | 'group' | 'task'>(() => (taskId.value ? 'task' : 'game'));
const materialTargetId = computed<string | null>(() => (taskId.value ? taskId.value : null));
const materialTitle = computed(() => (selectedTask.value ? `Материалы задачи «${selectedTask.value.title}»` : 'Материалы игры'));
</script>

<template>
  <div v-if="open" class="modal-backdrop" @click.self="close">
    <div class="modal wide" role="dialog" aria-modal="true">
      <div class="modal-header">
        <div>
          <h2>Оценивание попытки</h2>
          <div class="muted small">Универсальный интерфейс: команда, задача, абсолютный балл и результат.</div>
        </div>
        <button class="btn small ghost" @click="close">✕</button>
      </div>

      <div v-if="gameFinished" class="alert warning" style="margin-bottom: 12px">Игра завершена — новые попытки недоступны.</div>
      <div v-if="error" class="alert error" style="margin-bottom: 12px">{{ error }}</div>

      <div class="stack">
        <div class="form-grid">
          <label class="field">
            Команда
            <select v-model="teamId" :disabled="submitting">
              <option value="">— выберите команду —</option>
              <option v-for="t in activeTeams" :key="t.id" :value="t.id">Команда {{ t.number }}</option>
            </select>
          </label>
          <label class="field">
            Задача
            <select v-model="taskId" :disabled="submitting">
              <option value="">— выберите задачу —</option>
              <optgroup v-for="grp in tasksByGroup" :key="grp.group.id" :label="grp.group.name">
                <option v-for="t in grp.tasks" :key="t.id" :value="t.id">{{ t.title }}</option>
              </optgroup>
            </select>
            <span v-if="ctx.tasks.value.length === 0" class="hint">Задач пока нет — добавьте их в блоке управления ниже.</span>
          </label>
        </div>

        <div class="row between">
          <div class="row">
            <button class="btn small" :disabled="!taskId" @click="materialsOpen = true">Материалы задачи</button>
            <span class="muted small">{{ selectedTask ? selectedTask.title : 'Задача не выбрана' }}</span>
          </div>
          <div>
            <span v-if="lockStatus === 'held'" class="badge success">Блокировка у вас ({{ lockKey }})</span>
            <span v-else-if="lockStatus === 'acquiring'" class="badge warning">Захват блокировки…</span>
            <span v-else-if="lockStatus === 'conflict'" class="badge danger">
              Занято: {{ lockHolder?.display_name || lockHolder?.username }} (вкладка {{ lockHolder?.tab_id }})
            </span>
            <span v-else-if="lockStatus === 'error'" class="badge danger">{{ lockError }}</span>
            <span v-else class="badge">Блокировка не захвачена</span>
          </div>
        </div>
        <div v-if="lockStatus === 'conflict' || lockStatus === 'error'" class="row">
          <button class="btn small" :disabled="!taskId || !teamId" @click="acquireCurrent">Повторить захват блокировки</button>
          <span class="muted small">Пара «задача + команда» блокируется другим ведущим для предотвращения двойного оценивания.</span>
        </div>

        <div>
          <div class="row" style="margin-bottom: 6px">
            <strong class="small">Результат попытки</strong>
          </div>
          <div class="row">
            <div class="outcome-toggle">
              <button type="button" class="scored" :class="{ active: outcome === 'scored' }" @click="outcome = 'scored'">Scored — засчитано</button>
              <button
                v-if="allowFailed"
                type="button"
                class="failed"
                :class="{ active: outcome === 'failed' }"
                @click="outcome = 'failed'"
              >
                Failed — неудачная
              </button>
            </div>
            <span v-if="outcome === 'failed'" class="muted small">Штраф применяется в Lua-логике игры; поле балла можно оставить 0.</span>
          </div>
        </div>

        <label class="field">
          Абсолютный балл
          <input v-model.number="score" type="number" step="any" placeholder="Например, 5" :disabled="submitting" />
          <span v-if="quickScores.length > 0" class="hint">Быстрый выбор:</span>
        </label>
        <div v-if="quickScores.length > 0" class="quick-scores" style="margin-top: -6px">
          <button v-for="q in quickScores" :key="q" type="button" class="btn small" :class="{ active: score === q }" @click="applyQuick(q)">
            {{ q }}
          </button>
          <button type="button" class="btn small" @click="score = 0">0</button>
        </div>

        <details :open="payloadOpen" @toggle="payloadOpen = ($event.target as HTMLDetailsElement).open">
          <summary class="muted small" style="cursor: pointer">Дополнительные данные попытки (payload, JSON, необязательно)</summary>
          <label class="field" style="margin-top: 8px">
            <textarea v-model="payloadText" rows="3" placeholder='{"comment": "..."}' :disabled="submitting"></textarea>
          </label>
        </details>

        <div v-if="lastCreatedId" class="alert success">
          Попытка сохранена. Её можно отменить во вкладке «История».
        </div>
      </div>

      <div class="modal-footer">
        <button class="btn" @click="close">Отмена</button>
        <button class="btn primary" :disabled="!canSubmit" @click="submit">
          {{ submitting ? 'Сохранение…' : 'Сохранить попытку' }}
        </button>
      </div>
    </div>

    <MaterialsDialog
      :open="materialsOpen"
      :game-id="ctx.gameId"
      :target-type="materialTargetType"
      :target-id="materialTargetId"
      :title="materialTitle"
      @close="materialsOpen = false"
    />
  </div>
</template>
