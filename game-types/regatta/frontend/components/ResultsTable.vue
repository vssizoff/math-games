<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import AnimatedNumber from './AnimatedNumber.vue';
import {
  computePlaces,
  prizeClass,
  prizeLabel,
  sortedPublishedRounds,
  sortedTeams,
  viewArray,
  type TeamRow,
} from '../utils';

const props = defineProps<{
  view: any;
  compact?: boolean;
}>();

const wrapper = ref<HTMLElement | null>(null);
const scale = ref(1);
let resizeObserver: ResizeObserver | null = null;

const rounds = computed(() => sortedPublishedRounds(props.view));
const taskCount = computed(() => rounds.value.reduce((sum, round) => sum + (round.tasks?.length || 0), 0));
const allPublished = computed(() => {
  if (props.view?.all_published) return true;
  const total = Number(props.view?.round_count || 0);
  return total > 0 && rounds.value.length === total;
});

const teams = computed<TeamRow[]>(() => {
  const sorted = sortedTeams(props.view);
  const withPlaces = computePlaces(sorted, allPublished.value);
  return withPlaces.map((team) => {
    const serverPlace = viewArray<any>(props.view?.final_places).find((p: any) => p.team_id === team.team_id)?.place;
    return { ...team, place: serverPlace ?? team.place };
  });
});

// Detect newly published round tasks to animate their columns in from the left.
const knownTaskIds = ref<Set<string>>(new Set());
const enteringTaskIds = ref<Set<string>>(new Set());
let enterTimer: number | null = null;

watch(
  () => rounds.value.flatMap((round) => (round.tasks || []).map((task: any) => String(task.id))),
  (ids) => {
    const fresh = ids.filter((id) => !knownTaskIds.value.has(id));
    if (knownTaskIds.value.size > 0 && fresh.length > 0) {
      enteringTaskIds.value = new Set(fresh);
      if (enterTimer !== null) window.clearTimeout(enterTimer);
      enterTimer = window.setTimeout(() => {
        enteringTaskIds.value = new Set();
        enterTimer = null;
      }, 900);
    }
    knownTaskIds.value = new Set([...knownTaskIds.value, ...ids]);
  },
  { immediate: true },
);

const idealWidth = computed(() => 230 + taskCount.value * 112);

function updateScale() {
  const el = wrapper.value;
  if (!el) return;
  const available = el.clientWidth || 1280;
  scale.value = Math.min(1.5, Math.max(0.55, available / idealWidth.value));
}

watch(taskCount, () => {
  void nextTick(updateScale);
});

onMounted(() => {
  updateScale();
  if (typeof ResizeObserver !== 'undefined' && wrapper.value) {
    resizeObserver = new ResizeObserver(updateScale);
    resizeObserver.observe(wrapper.value);
  } else {
    window.addEventListener('resize', updateScale);
  }
});

onBeforeUnmount(() => {
  resizeObserver?.disconnect();
  window.removeEventListener('resize', updateScale);
  if (enterTimer !== null) window.clearTimeout(enterTimer);
});

function scoreFor(team: TeamRow, taskId: string): number {
  return Number(team.scores?.[taskId] || 0);
}

function solvedCount(task: any): number {
  if (typeof task.solved === 'number') return task.solved;
  return (task.results || []).filter((r: any) => Number(r.score || 0) > 0).length;
}

function fullCount(task: any): number {
  if (typeof task.full_score === 'number') return task.full_score;
  return (task.results || []).filter((r: any) => Number(r.score || 0) === Number(task.max_score || 0)).length;
}
</script>

<template>
  <div
    ref="wrapper"
    class="regatta-table-wrap"
    :class="{ compact }"
    :style="{ '--table-scale': scale, '--table-min-width': Math.max(560, idealWidth * 0.58) + 'px' }"
  >
    <div class="regatta-table-scroll">
      <table class="regatta-results-table" data-testid="regatta-results-table">
        <colgroup>
          <col class="col-team" />
          <col class="col-total" />
          <template v-for="round in rounds" :key="'cols-' + round.number">
            <col v-for="task in round.tasks" :key="'col-' + task.id" class="col-task" />
          </template>
        </colgroup>
        <thead>
          <tr class="round-header-row">
            <th rowspan="2" class="team-col-head">Команда</th>
            <th rowspan="2" class="total-col-head">Итого</th>
            <th
              v-for="round in rounds"
              :key="'round-head-' + round.number"
              :colspan="round.tasks.length"
              class="round-head"
            >
              Раунд {{ round.number }}
            </th>
          </tr>
          <tr class="task-header-row">
            <template v-for="round in rounds" :key="'task-heads-' + round.number">
              <th
                v-for="task in round.tasks"
                :key="'task-head-' + task.id"
                class="task-head"
                :class="{ 'is-new': enteringTaskIds.has(String(task.id)) }"
                :title="`${task.label} · максимум ${task.max_score}`"
              >
                <span class="task-label">{{ task.label }}</span>
                <span class="task-max">макс. {{ task.max_score }}</span>
              </th>
            </template>
          </tr>
        </thead>
        <TransitionGroup name="team-row" tag="tbody" class="team-rows">
          <tr
            v-for="team in teams"
            :key="team.team_id"
            class="team-row"
            :class="prizeClass(team.place)"
            :data-team-id="team.team_id"
          >
            <td class="team-cell">
              <span class="team-number">Команда {{ team.team_number }}</span>
              <span v-if="prizeLabel(team.place)" class="prize-badge">{{ prizeLabel(team.place) }}</span>
            </td>
            <td class="total-cell">
              <AnimatedNumber :value="team.total" :aria-label="`Итого команды ${team.team_number}: ${team.total}`" />
            </td>
            <template v-for="round in rounds" :key="'cells-' + round.number + '-' + team.team_id">
              <td
                v-for="task in round.tasks"
                :key="'cell-' + team.team_id + '-' + task.id"
                class="score-cell"
                :class="{ 'is-new': enteringTaskIds.has(String(task.id)), 'score-zero': scoreFor(team, task.id) === 0 }"
              >
                <AnimatedNumber
                  :value="scoreFor(team, task.id)"
                  :aria-label="`Команда ${team.team_number}, ${task.label}: ${scoreFor(team, task.id)}`"
                />
              </td>
            </template>
          </tr>
        </TransitionGroup>
        <tbody class="stats-body">
          <tr class="stats-row">
            <td class="team-cell stats-label">Решили</td>
            <td class="total-cell stats-total-cell"></td>
            <template v-for="round in rounds" :key="'solved-' + round.number">
              <td
                v-for="task in round.tasks"
                :key="'solved-' + task.id"
                class="score-cell stats-cell"
                :class="{ 'is-new': enteringTaskIds.has(String(task.id)) }"
              >
                <AnimatedNumber :value="solvedCount(task)" :aria-label="`${task.label}: решили ${solvedCount(task)}`" />
              </td>
            </template>
          </tr>
          <tr class="stats-row">
            <td class="team-cell stats-label">Полный балл</td>
            <td class="total-cell stats-total-cell"></td>
            <template v-for="round in rounds" :key="'full-' + round.number">
              <td
                v-for="task in round.tasks"
                :key="'full-' + task.id"
                class="score-cell stats-cell"
                :class="{ 'is-new': enteringTaskIds.has(String(task.id)) }"
              >
                <AnimatedNumber :value="fullCount(task)" :aria-label="`${task.label}: полный балл ${fullCount(task)}`" />
              </td>
            </template>
          </tr>
        </tbody>
      </table>
    </div>
  </div>
</template>

<style scoped>
.regatta-table-wrap {
  width: 100%;
  font-size: calc(16px * var(--table-scale, 1));
}
.regatta-table-wrap.compact {
  font-size: calc(13px * var(--table-scale, 1));
}
.regatta-table-scroll {
  width: 100%;
  overflow-x: auto;
  overflow-y: hidden;
  border-radius: 16px;
  border: 1px solid rgba(148, 163, 184, 0.25);
  background: rgba(255, 255, 255, 0.04);
}
.regatta-results-table {
  width: 100%;
  min-width: var(--table-min-width, 560px);
  border-collapse: separate;
  border-spacing: 0;
  table-layout: auto;
}
.regatta-results-table th,
.regatta-results-table td {
  padding: 0.55em 0.7em;
  text-align: center;
  white-space: nowrap;
  border-bottom: 1px solid rgba(148, 163, 184, 0.18);
}
.regatta-results-table thead th {
  font-weight: 700;
  letter-spacing: 0.02em;
  background: rgba(15, 23, 42, 0.55);
  color: #e2e8f0;
}
.team-col-head,
.team-cell {
  text-align: left !important;
  min-width: 13em;
}
.round-head {
  border-left: 1px solid rgba(148, 163, 184, 0.25);
  font-size: 0.86em;
  color: #bfdbfe !important;
  text-transform: uppercase;
}
.task-head {
  border-left: 1px solid rgba(148, 163, 184, 0.14);
  background: rgba(30, 41, 59, 0.6) !important;
}
.task-label {
  display: block;
  font-size: 1.12em;
  font-weight: 800;
}
.task-max {
  display: block;
  font-size: 0.62em;
  font-weight: 400;
  opacity: 0.68;
}
.team-cell {
  font-weight: 700;
}
.team-number {
  display: inline-block;
}
.prize-badge {
  display: inline-block;
  margin-left: 0.5em;
  padding: 0.12em 0.5em;
  border-radius: 999px;
  font-size: 0.65em;
  font-weight: 800;
  background: rgba(15, 23, 42, 0.4);
  color: #f8fafc;
}
.total-cell {
  font-weight: 800;
  font-size: 1.18em;
  color: #f8fafc;
  background: rgba(15, 23, 42, 0.22);
}
.score-cell {
  font-weight: 700;
  font-size: 1.08em;
}
.score-cell.score-zero {
  color: rgba(226, 232, 240, 0.48);
  font-weight: 500;
}
/* Prize highlights use flat backgrounds (no row gradient) so the Итого column stays uniform. */
.team-row.place-1 {
  background: rgba(250, 204, 21, 0.16);
  box-shadow: inset 4px 0 0 #facc15;
  transition: background-color 0.35s ease, box-shadow 0.35s ease;
}
.team-row.place-1 .total-cell {
  background: transparent;
}
.team-row.place-1 .prize-badge {
  background: #facc15;
  color: #422006;
}
.team-row.place-2 {
  background: rgba(203, 213, 225, 0.14);
  box-shadow: inset 4px 0 0 #cbd5e1;
  transition: background-color 0.35s ease, box-shadow 0.35s ease;
}
.team-row.place-2 .total-cell {
  background: transparent;
}
.team-row.place-2 .prize-badge {
  background: #cbd5e1;
  color: #1e293b;
}
.team-row.place-3 {
  background: rgba(217, 119, 6, 0.15);
  box-shadow: inset 4px 0 0 #d97706;
  transition: background-color 0.35s ease, box-shadow 0.35s ease;
}
.team-row.place-3 .total-cell {
  background: transparent;
}
.team-row.place-3 .prize-badge {
  background: #d97706;
  color: #fff7ed;
}
.stats-body .stats-row td {
  border-bottom: none;
  border-top: 1px solid rgba(148, 163, 184, 0.28);
  background: rgba(15, 23, 42, 0.34);
  font-weight: 700;
  color: #cbd5e1;
}
.stats-body .stats-row:first-child td {
  border-top-width: 2px;
}
.stats-body .stats-label {
  color: #f1f5f9;
  text-transform: uppercase;
  font-size: 0.78em;
  letter-spacing: 0.06em;
}
.stats-total-cell {
  background: transparent !important;
}
.stats-cell {
  color: #93c5fd !important;
  font-size: 0.98em !important;
}
.team-row-move {
  transition: transform 0.55s cubic-bezier(0.22, 0.61, 0.36, 1);
}
.task-head.is-new,
.score-cell.is-new {
  animation: regatta-col-in 0.55s cubic-bezier(0.22, 0.61, 0.36, 1) both;
}
@keyframes regatta-col-in {
  from {
    opacity: 0;
    transform: translateX(-28px);
    background-color: rgba(59, 130, 246, 0.32);
  }
  to {
    opacity: 1;
    transform: translateX(0);
  }
}
@media (prefers-reduced-motion: reduce) {
  .team-row-move,
  .team-row.place-1,
  .team-row.place-2,
  .team-row.place-3 {
    transition: none;
  }
  .task-head.is-new,
  .score-cell.is-new {
    animation: none;
  }
}
</style>
