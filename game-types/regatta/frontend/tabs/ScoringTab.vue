<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { api, errorMessage, type AttemptDTO, type LockInfo } from '@/core/api';
import { usePresenterContext } from '@/core/tabs/contracts';
import ConfirmDialog from '@/shared/components/ConfirmDialog.vue';
import { viewArray } from '../utils';

const ctx = usePresenterContext();

const view = computed<any>(() => ctx.view.value || {});
const game = computed(() => ctx.game.value);
const finished = computed<boolean>(() => !!game.value?.finished || !!view.value.finished || view.value.phase === 'finished');

function genId(): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') return crypto.randomUUID();
  return 'a-' + Date.now().toString(16) + '-' + Math.random().toString(16).slice(2);
}

const scoringTasks = computed(() => {
  const rounds = new Map<number, any>();
  for (const r of viewArray(view.value.rounds)) rounds.set(Number(r.number), r);
  return viewArray(view.value.tasks).map((task: any) => {
    const r = rounds.get(Number(task.round));
    const roundStatus = r?.status || 'waiting';
    return {
      ...task,
      round_status: roundStatus,
      scoring_enabled: roundStatus === 'checking' || roundStatus === 'published',
    };
  });
});

const activeTeams = computed(() =>
  [...(ctx.teams.value || [])].filter((team) => team.active).sort((a, b) => a.number - b.number),
);

const selectedTeamId = ref('');
const selectedTaskId = ref('');
const score = ref<number | null>(null);
const submitting = ref(false);
const scoringError = ref('');
const actionId = ref(genId());

const selectedTeam = computed(() => activeTeams.value.find((team) => team.id === selectedTeamId.value) || null);
const selectedTask = computed(() => scoringTasks.value.find((task: any) => task.id === selectedTaskId.value) || null);
const taskMaxScore = computed(() => Number(selectedTask.value?.max_score ?? 0));
const canScoreSelectedTask = computed(() => !!selectedTask.value && selectedTask.value.scoring_enabled === true);

const quickOptions = computed<number[]>(() => {
  const max = taskMaxScore.value;
  const raw = Array.isArray(game.value?.quick_scores) ? game.value!.quick_scores : [1, 2, 3, 5, 10];
  const set = new Set<number>([0, max]);
  for (const value of raw) {
    const n = Number(value);
    if (Number.isFinite(n) && n >= 0 && n <= max && Number.isInteger(n)) set.add(n);
  }
  return [...set].sort((a, b) => a - b);
});

const LOCK_RETRY_MS = 1000;
const lockStatus = ref<'none' | 'acquiring' | 'held' | 'conflict' | 'error'>('none');
const lockHolder = ref<LockInfo | null>(null);
const lockError = ref('');
let lockToken = 0;
let heldKey: string | null = null;
let lockRetryTimer: number | null = null;

const lockKey = computed(() => (selectedTaskId.value && selectedTeamId.value ? `${selectedTaskId.value}:${selectedTeamId.value}` : ''));

function clearLockRetry() {
  if (lockRetryTimer !== null) {
    window.clearTimeout(lockRetryTimer);
    lockRetryTimer = null;
  }
}

function scheduleLockRetry(key: string) {
  clearLockRetry();
  lockRetryTimer = window.setTimeout(() => {
    lockRetryTimer = null;
    if (key !== lockKey.value || finished.value) return;
    if (lockStatus.value === 'held' || lockStatus.value === 'acquiring') return;
    void acquireCurrentLock();
  }, LOCK_RETRY_MS);
}

function releaseHeldLock() {
  clearLockRetry();
  lockToken++;
  if (heldKey) {
    const [taskId, teamId] = heldKey.split(':');
    if (taskId && teamId) ctx.releaseLock(taskId, teamId);
    heldKey = null;
  }
  lockStatus.value = 'none';
  lockHolder.value = null;
  lockError.value = '';
}

async function acquireCurrentLock() {
  const token = ++lockToken;
  const key = lockKey.value;
  clearLockRetry();
  if (!key) {
    lockStatus.value = 'none';
    lockHolder.value = null;
    lockError.value = '';
    return;
  }
  if (heldKey === key) {
    lockStatus.value = 'held';
    return;
  }
  if (finished.value) {
    lockStatus.value = 'none';
    lockHolder.value = null;
    return;
  }
  lockStatus.value = 'acquiring';
  lockHolder.value = null;
  lockError.value = '';
  let res;
  try {
    res = await ctx.acquireLock(selectedTaskId.value, selectedTeamId.value);
  } catch (e) {
    if (token !== lockToken || key !== lockKey.value) return;
    lockStatus.value = 'error';
    lockError.value = errorMessage(e);
    scheduleLockRetry(key);
    return;
  }
  if (token !== lockToken || key !== lockKey.value) {
    if (res.ok) ctx.releaseLock(selectedTaskId.value, selectedTeamId.value);
    return;
  }
  if (res.ok) {
    heldKey = key;
    lockStatus.value = 'held';
    clearLockRetry();
  } else if (res.holder) {
    lockStatus.value = 'conflict';
    lockHolder.value = res.holder;
    scheduleLockRetry(key);
  } else {
    lockStatus.value = 'error';
    lockError.value = res.error || 'Не удалось захватить блокировку';
    scheduleLockRetry(key);
  }
}

function onSelectionChanged() {
  clearLockRetry();
  const newKey = lockKey.value;
  if (heldKey && heldKey !== newKey) {
    const [taskId, teamId] = heldKey.split(':');
    if (taskId && teamId) ctx.releaseLock(taskId, teamId);
    heldKey = null;
  }
  void acquireCurrentLock();
}

watch([selectedTaskId, selectedTeamId], () => {
  scoringError.value = '';
  score.value = null;
  actionId.value = genId();
  onSelectionChanged();
  void loadAttempts();
});

watch(activeTeams, (teams) => {
  if (selectedTeamId.value && !teams.some((team) => team.id === selectedTeamId.value)) {
    selectedTeamId.value = '';
  }
});

watch(scoringTasks, (tasks) => {
  if (selectedTaskId.value && !tasks.some((task: any) => task.id === selectedTaskId.value)) {
    selectedTaskId.value = '';
  }
});

watch(finished, (value) => {
  if (value) clearLockRetry();
});

// Attempt history for selected pair (standard core attempts, not stored in Lua state).
const attempts = ref<AttemptDTO[]>([]);
const attemptsLoading = ref(false);
const attemptsError = ref('');
let attemptSeq = 0;

async function loadAttempts() {
  const seq = ++attemptSeq;
  if (!selectedTaskId.value || !selectedTeamId.value) {
    attempts.value = [];
    attemptsError.value = '';
    return;
  }
  attemptsLoading.value = true;
  attemptsError.value = '';
  try {
    const res = await api.history(ctx.gameId, {
      team_id: selectedTeamId.value,
      task_id: selectedTaskId.value,
      limit: 80,
    });
    if (seq !== attemptSeq) return;
    const seen = new Set<string>();
    const list: AttemptDTO[] = [];
    for (const item of res.items) {
      if (item.kind === 'attempt' && item.event_type === 'attempt.created' && item.attempt) {
        if (seen.has(item.attempt.id)) continue;
        seen.add(item.attempt.id);
        list.push(item.attempt);
      }
    }
    list.sort((a, b) => new Date(b.created_at).getTime() - new Date(a.created_at).getTime());
    attempts.value = list;
  } catch (e) {
    if (seq === attemptSeq) attemptsError.value = errorMessage(e);
  } finally {
    if (seq === attemptSeq) attemptsLoading.value = false;
  }
}

watch(
  () => ctx.revision.value,
  () => {
    if (selectedTaskId.value && selectedTeamId.value) void loadAttempts();
  },
);

const effectiveScore = computed<number>(() => {
  const latest = attempts.value.find((attempt) => !attempt.cancelled_at);
  return latest ? latest.score : 0;
});

const canSubmitAttempt = computed(
  () =>
    !submitting.value &&
    !finished.value &&
    !!selectedTeamId.value &&
    !!selectedTaskId.value &&
    canScoreSelectedTask.value &&
    lockStatus.value === 'held',
);

function applyQuick(value: number) {
  score.value = value;
}

async function submitAttempt() {
  scoringError.value = '';
  if (!selectedTeamId.value || !selectedTaskId.value) {
    scoringError.value = 'Выберите команду и задачу';
    return;
  }
  if (!canScoreSelectedTask.value) {
    scoringError.value = 'Баллы можно выставлять только в проверке или после публикации раунда';
    return;
  }
  if (lockStatus.value !== 'held') {
    scoringError.value = 'Сначала захватите блокировку пары «задача + команда»';
    return;
  }
  const value = Number(score.value);
  if (score.value === null || !Number.isInteger(value) || value < 0 || value > taskMaxScore.value) {
    scoringError.value = `Введите целое число от 0 до ${taskMaxScore.value}`;
    return;
  }
  submitting.value = true;
  try {
    const created = await ctx.createAttempt({
      team_id: selectedTeamId.value,
      task_id: selectedTaskId.value,
      score: value,
      outcome: 'scored',
      action_id: actionId.value,
    });
    ctx.notify('success', `Балл ${created.score} сохранён: команда №${created.team_number}`);
    actionId.value = genId();
    score.value = null;
    await loadAttempts();
    // Release after successful entry so other presenters can score the pair.
    const targetKey = lockKey.value;
    if (targetKey) {
      const [taskId, teamId] = targetKey.split(':');
      if (taskId && teamId) ctx.releaseLock(taskId, teamId);
      if (heldKey === targetKey) heldKey = null;
      lockToken++;
      await acquireCurrentLock();
    }
  } catch (e) {
    scoringError.value = errorMessage(e);
  } finally {
    submitting.value = false;
  }
}

const cancelTarget = ref<AttemptDTO | null>(null);
const cancelReason = ref('');
const cancelling = ref(false);
const cancelError = ref('');

function askCancelAttempt(attempt: AttemptDTO) {
  cancelTarget.value = attempt;
  cancelReason.value = '';
  cancelError.value = '';
}

async function confirmCancelAttempt() {
  const target = cancelTarget.value;
  if (!target) return;
  cancelling.value = true;
  cancelError.value = '';
  try {
    await ctx.cancelAttempt(target.id, cancelReason.value.trim() || undefined);
    ctx.notify('success', 'Попытка отменена');
    cancelTarget.value = null;
    await loadAttempts();
  } catch (e) {
    cancelError.value = errorMessage(e);
  } finally {
    cancelling.value = false;
  }
}

onMounted(() => {
  void ctx.refreshData();
});

onBeforeUnmount(() => {
  releaseHeldLock();
});

function formatAttemptTime(value: string): string {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return date.toLocaleTimeString('ru-RU', { hour: '2-digit', minute: '2-digit', second: '2-digit' });
}
</script>

<template>
  <div class="stack regatta-scoring-tab">
    <div v-if="ctx.runtimeError.value" class="alert error">
      Ошибка runtime игры: {{ ctx.runtimeError.value }}. Откройте вкладку «Состояние», чтобы пересоздать runtime или исправить state.
    </div>
    <div v-if="finished" class="alert info">
      Игра завершена — изменения недоступны.
    </div>

    <section class="card regatta-scoring-card">
      <div class="section-title">
        <div>
          <h2 style="margin: 0">Оценивание</h2>
          <div class="muted small">
            Стандартные попытки ядра: команда + задача, абсолютный целый балл 0..максимум. Каждая оценка — новая попытка; последняя действующая попытка определяет результат.
          </div>
        </div>
        <span v-if="!finished && !scoringTasks.some((t: any) => t.scoring_enabled)" class="badge warning">
          Оценивание доступно в проверке или после публикации раунда
        </span>
      </div>

      <div class="regatta-scoring-grid">
        <div>
          <div class="regatta-subhead">Команда</div>
          <div class="regatta-team-buttons">
            <button
              v-for="team in activeTeams"
              :key="team.id"
              type="button"
              class="btn small"
              :class="{ active: selectedTeamId === team.id, primary: selectedTeamId === team.id }"
              :disabled="submitting || finished"
              :data-team-number="team.number"
              @click="selectedTeamId = team.id"
            >
              №{{ team.number }}
            </button>
            <span v-if="activeTeams.length === 0" class="muted small">Нет активных команд</span>
          </div>
        </div>

        <div>
          <div class="regatta-subhead">Задача</div>
          <div class="regatta-task-buttons">
            <button
              v-for="task in scoringTasks"
              :key="task.id"
              type="button"
              class="btn small regatta-task-btn"
              :class="{ primary: selectedTaskId === task.id }"
              :disabled="submitting || finished || !task.scoring_enabled"
              :title="`${task.label}: максимум ${task.max_score}; раунд ${task.round} (${task.round_status})`"
              :data-task-label="task.label"
              @click="selectedTaskId = task.id"
            >
              <span>{{ task.label }}</span>
              <small>до {{ task.max_score }}</small>
            </button>
            <span v-if="scoringTasks.length === 0" class="muted small">Задачи ещё не созданы</span>
          </div>
        </div>
      </div>

      <div v-if="selectedTask || selectedTeam" class="regatta-selection-summary">
        <span v-if="selectedTeam">Команда №{{ selectedTeam.number }}</span>
        <span v-if="selectedTask">{{ selectedTask.label }} · максимум {{ selectedTask.max_score }}</span>
        <span v-if="selectedTask && selectedTeam">Текущий результат: <strong>{{ effectiveScore }}</strong></span>
      </div>

      <div class="regatta-lock-row">
        <span v-if="lockStatus === 'held'" class="badge success">Блокировка у вас</span>
        <span v-else-if="lockStatus === 'acquiring'" class="badge warning">Захват блокировки…</span>
        <span v-else-if="lockStatus === 'conflict'" class="badge danger">
          Занято: {{ lockHolder?.display_name || lockHolder?.username }} (вкладка {{ lockHolder?.tab_id }}) · повторяем автоматически
        </span>
        <span v-else-if="lockStatus === 'error'" class="badge danger">{{ lockError }} · повторяем автоматически</span>
        <span v-else class="badge">Блокировка не захвачена</span>
      </div>

      <div v-if="scoringError" class="alert error" style="margin-bottom: 10px">{{ scoringError }}</div>

      <div class="regatta-score-entry">
        <label class="field" style="max-width: 220px">
          Абсолютный балл
          <input
            v-model.number="score"
            type="number"
            min="0"
            :max="taskMaxScore"
            step="1"
            :disabled="!canScoreSelectedTask || submitting || finished"
            placeholder="0…{{ taskMaxScore }}"
            data-testid="regatta-score-input"
            @keydown.enter.prevent="submitAttempt"
          />
        </label>
        <div class="regatta-quick-scores">
          <button
            v-for="value in quickOptions"
            :key="value"
            type="button"
            class="btn small"
            :class="{ active: score === value, primary: score === value }"
            :disabled="!canScoreSelectedTask || submitting || finished"
            @click="applyQuick(value)"
          >
            {{ value }}
          </button>
        </div>
        <button
          class="btn primary"
          data-action="submit-attempt"
          :disabled="!canSubmitAttempt"
          @click="submitAttempt"
        >
          {{ submitting ? 'Сохранение…' : 'Сохранить балл' }}
        </button>
      </div>
      <div class="muted small" style="margin-top: 6px">
        Повторное сохранение создаёт новую попытку (переоценка). Отменить попытку можно в списке ниже; после отмены
        восстанавливается предыдущая действующая попытка.
      </div>
    </section>

    <section v-if="selectedTask && selectedTeam" class="card">
      <div class="section-title">
        <div>
          <h2 style="margin: 0">Попытки: команда №{{ selectedTeam.number }}, {{ selectedTask.label }}</h2>
          <div class="muted small">История общих попыток ядра (без хранения в state игры).</div>
        </div>
        <button class="btn small" :disabled="attemptsLoading" @click="loadAttempts">Обновить</button>
      </div>
      <div v-if="attemptsError" class="alert error" style="margin-bottom: 10px">{{ attemptsError }}</div>
      <div v-if="attemptsLoading && attempts.length === 0" class="muted small">Загрузка попыток…</div>
      <div v-else-if="attempts.length === 0" class="empty">Попыток для этой пары ещё нет.</div>
      <div v-else class="stack" style="gap: 6px">
        <div
          v-for="attempt in attempts"
          :key="attempt.id"
          class="history-item regatta-attempt-item"
          :class="{ cancelled: !!attempt.cancelled_at }"
        >
          <div class="row" style="gap: 10px; align-items: center; flex-wrap: wrap">
            <strong>{{ attempt.score }}</strong>
            <span class="muted small">{{ formatAttemptTime(attempt.created_at) }}</span>
            <span class="muted small">{{ attempt.presenter_display_name || attempt.presenter_username }}</span>
            <span v-if="attempt.cancelled_at" class="badge danger">отменена</span>
            <span v-else-if="attempt.id === attempts.find((a) => !a.cancelled_at)?.id" class="badge success">действующая</span>
            <span class="grow"></span>
            <button
              v-if="!attempt.cancelled_at && !finished"
              class="btn small danger"
              :disabled="submitting || cancelling"
              @click="askCancelAttempt(attempt)"
            >
              Отменить
            </button>
          </div>
        </div>
      </div>
    </section>

    <ConfirmDialog
      :open="!!cancelTarget"
      title="Отменить попытку?"
      :message="cancelTarget ? `Попытка с баллом ${cancelTarget.score} будет помечена как отменённая. Запись сохранится в истории; результат команды вернётся к предыдущей действующей попытке или 0.` : ''"
      confirm-label="Отменить попытку"
      danger
      :busy="cancelling"
      @confirm="confirmCancelAttempt"
      @cancel="cancelTarget = null"
    >
      <label class="field" style="margin-top: 10px">
        Причина отмены (необязательно)
        <input v-model="cancelReason" type="text" maxlength="500" :disabled="cancelling" />
      </label>
      <div v-if="cancelError" class="alert error" style="margin-top: 8px">{{ cancelError }}</div>
    </ConfirmDialog>
  </div>
</template>

<style scoped>
.regatta-scoring-card {
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.regatta-scoring-grid {
  display: grid;
  grid-template-columns: minmax(220px, 1fr) minmax(280px, 2fr);
  gap: 16px;
}
@media (max-width: 760px) {
  .regatta-scoring-grid {
    grid-template-columns: 1fr;
  }
}
.regatta-subhead {
  font-weight: 700;
  margin-bottom: 6px;
}
.regatta-team-buttons,
.regatta-task-buttons,
.regatta-quick-scores {
  display: flex;
  gap: 6px;
  flex-wrap: wrap;
}
.regatta-task-btn {
  display: inline-flex;
  flex-direction: column;
  align-items: center;
  min-width: 62px;
}
.regatta-task-btn small {
  font-size: 0.68em;
  opacity: 0.72;
}
.regatta-selection-summary {
  display: flex;
  gap: 14px;
  flex-wrap: wrap;
  padding: 8px 10px;
  border-radius: 10px;
  background: rgba(59, 130, 246, 0.08);
}
.regatta-lock-row {
  display: flex;
  gap: 8px;
  align-items: center;
  flex-wrap: wrap;
}
.regatta-score-entry {
  display: flex;
  align-items: flex-end;
  gap: 12px;
  flex-wrap: wrap;
}
.regatta-score-entry .regatta-quick-scores {
  padding-bottom: 4px;
}
.regatta-attempt-item.cancelled {
  opacity: 0.6;
}
</style>
