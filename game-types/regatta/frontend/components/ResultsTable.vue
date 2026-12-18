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
const fontSize = ref(24);
let resizeObserver: ResizeObserver | null = null;

const rounds = computed(() => sortedPublishedRounds(props.view));
const taskCount = computed(() => rounds.value.reduce((sum, round) => sum + (round.tasks?.length || 0), 0));
const roundCount = computed(() => Number(props.view?.round_count || rounds.value.length || 0));
const allPublished = computed(() => {
  if (props.view?.all_published) return true;
  const total = Number(props.view?.round_count || 0);
  return total > 0 && rounds.value.length === total;
});

type RankedTeam = TeamRow & { rank: number };

function currentRank(sorted: TeamRow[], index: number): number {
  const total = Number(sorted[index]?.total || 0);
  let rank = index + 1;
  for (let i = index - 1; i >= 0; i -= 1) {
    if (Number(sorted[i].total || 0) !== total) break;
    rank = i + 1;
  }
  return rank;
}

const teams = computed<RankedTeam[]>(() => {
  const sorted = sortedTeams(props.view);
  const withPlaces = computePlaces(sorted, allPublished.value);
  return withPlaces.map((team, index) => {
    const serverPlace = viewArray<any>(props.view?.final_places).find((p: any) => p.team_id === team.team_id)?.place;
    const place = serverPlace ?? team.place;
    return { ...team, place, rank: place ?? currentRank(sorted, index) };
  });
});

const leaders = computed(() => {
  const top = teams.value[0];
  if (!top || Number(top.total) <= 0) return [];
  const total = Number(top.total);
  return teams.value.filter((team) => Number(team.total) === total);
});

const leaderText = computed(() => {
  if (leaders.value.length === 0) return '';
  const numbers = leaders.value.map((team) => team.team_number);
  const joined = numbers.length === 2 ? `${numbers[0]} и ${numbers[1]}` : numbers.join(', ');
  const label = numbers.length === 1 ? `Лидер: Команда ${numbers[0]}` : `Лидеры: Команды ${joined}`;
  return `${label} · ${leaders.value[0].total}`;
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

const minFontSize = computed(() => props.compact ? 15 : 19);
// Reserve just enough room for the summary columns and let the tasks share the rest.
const tableUnits = computed(() => 11.8 + taskCount.value * (props.compact ? 4.5 : 3.6));

function updateScale() {
  const el = wrapper.value;
  if (!el) return;
  fontSize.value = Math.min(props.compact ? 19 : 42, Math.max(minFontSize.value, el.clientWidth / tableUnits.value));
}

watch([tableUnits, minFontSize], () => {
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
    :style="{ '--table-font-size': `${fontSize}px`, '--table-min-width': `${tableUnits * minFontSize}px` }"
  >
    <div v-if="!compact" class="regatta-table-meta">
      <span>Раундов: <strong>{{ rounds.length }}</strong> из {{ roundCount }}</span>
      <span>Команд: <strong>{{ teams.length }}</strong></span>
      <span v-if="leaderText">{{ leaderText }}</span>
    </div>
    <div class="regatta-table-scroll" tabindex="0" role="region" aria-label="Таблица результатов">
      <table class="regatta-results-table" data-testid="regatta-results-table">
        <colgroup>
          <col class="col-place" />
          <col class="col-team" />
          <col class="col-total" />
          <template v-for="round in rounds" :key="'cols-' + round.number">
            <col v-for="task in round.tasks" :key="'col-' + task.id" class="col-task" />
          </template>
        </colgroup>
        <thead>
          <tr class="round-header-row">
            <th :rowspan="taskCount ? 2 : 1" scope="col" class="place-col-head">Место</th>
            <th :rowspan="taskCount ? 2 : 1" scope="col" class="team-col-head">Команда</th>
            <th :rowspan="taskCount ? 2 : 1" scope="col">Итого</th>
            <th
              v-for="round in rounds"
              :key="'round-head-' + round.number"
              :colspan="round.tasks.length"
              class="round-head"
            >
              Раунд {{ round.number }}
            </th>
          </tr>
          <tr v-if="taskCount" class="task-header-row">
            <template v-for="round in rounds" :key="'task-heads-' + round.number">
              <th
                v-for="task in round.tasks"
                :key="'task-head-' + task.id"
                scope="col"
                class="task-head"
                :class="{ 'is-new': enteringTaskIds.has(String(task.id)) }"
                :title="`${task.label} · максимум ${task.max_score}`"
              >
                <span class="task-label">{{ task.label }}</span>
                <span v-if="compact" class="task-max">макс. {{ task.max_score }}</span>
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
            <td class="place-cell">
              <span class="place-number">{{ team.rank }}</span>
            </td>
            <th scope="row" class="team-cell">
              <span class="team-number">{{ team.team_number }}</span>
              <span v-if="prizeLabel(team.place)" class="prize-badge">{{ prizeLabel(team.place) }}</span>
            </th>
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
        <tbody v-if="taskCount" class="stats-body">
          <tr class="stats-row">
            <td class="place-cell stats-place-cell"></td>
            <th scope="row" class="team-cell stats-label">Решили</th>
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
            <td class="place-cell stats-place-cell"></td>
            <th scope="row" class="team-cell stats-label">Полный балл</th>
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
  min-width: 0;
  font-size: var(--table-font-size);
  --results-bg: #0d2b3e;
  --results-head: #173c52;
  --results-total: rgba(158, 216, 232, 0.08);
  --results-border: #2b566a;
  --results-text: #f2fbff;
  --results-muted: #a9c9d8;
  --results-accent: #9ed8e8;
  --results-sticky: #0f2e42;
  --results-gold: rgba(250, 204, 21, 0.16);
  --results-silver: rgba(203, 213, 225, 0.14);
  --results-bronze: rgba(217, 119, 6, 0.15);
  --results-gold-sticky: color-mix(in srgb, var(--results-sticky) 84%, #facc15 16%);
  --results-silver-sticky: color-mix(in srgb, var(--results-sticky) 82%, #cbd5e1 18%);
  --results-bronze-sticky: color-mix(in srgb, var(--results-sticky) 85%, #d97706 15%);
}
.regatta-table-wrap.compact {
  --results-bg: var(--surface);
  --results-head: var(--surface-2);
  --results-total: var(--accent-soft);
  --results-border: var(--border);
  --results-text: var(--text);
  --results-muted: var(--muted);
  --results-accent: var(--accent-text);
  --results-sticky: var(--surface);
  --results-gold: color-mix(in srgb, var(--surface), #facc15 16%);
  --results-silver: color-mix(in srgb, var(--surface), #94a3b8 18%);
  --results-bronze: color-mix(in srgb, var(--surface), #d97706 15%);
  --results-gold-sticky: var(--results-gold);
  --results-silver-sticky: var(--results-silver);
  --results-bronze-sticky: var(--results-bronze);
}
.regatta-table-wrap:not(.compact) {
  /* Wide projectors must still have room for 13 teams, headers and stats. */
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 6px;
  min-height: 0;
  font-size: min(var(--table-font-size), max(19px, 3.8dvh));
  line-height: 1.1;
}
.regatta-table-meta {
  display: flex;
  flex-wrap: wrap;
  gap: 2px 14px;
  padding: 0 4px 4px;
  border-bottom: 1px solid rgba(158, 216, 232, 0.14);
  color: var(--results-muted);
  font-size: clamp(11px, 0.44em, 17px);
}
.regatta-table-meta strong {
  color: var(--results-text);
}
.regatta-table-scroll {
  overflow: auto;
  border-radius: 10px;
  border: 1px solid var(--results-border);
  background: var(--results-bg);
  color: var(--results-text);
}
.regatta-table-wrap:not(.compact) .regatta-table-scroll {
  flex: 1;
  min-height: 0;
  background: linear-gradient(180deg, #0d2b3e 0%, #103a4f 48%, #0b2033 100%);
  box-shadow: inset 0 1px 0 rgba(158, 216, 232, 0.22);
}
.regatta-table-wrap:not(.compact) .regatta-results-table {
  height: 100%;
}
.regatta-table-scroll:focus-visible {
  outline: 2px solid var(--results-accent);
  outline-offset: 2px;
}
.regatta-results-table {
  width: 100%;
  min-width: var(--table-min-width, 560px);
  border-collapse: separate;
  border-spacing: 0;
}
.col-place {
  width: 2.8em;
}
.col-team {
  width: 5.4em;
}
.col-total {
  width: 3.6em;
}
.regatta-results-table th,
.regatta-results-table td {
  padding: 0.28em 0.3em;
  text-align: center;
  white-space: nowrap;
  border-bottom: 1px solid var(--results-border);
}
.regatta-table-wrap:not(.compact) :is(th, td) {
  padding-block: 1px;
}
.regatta-table-wrap:not(.compact) thead th {
  padding-block: 2px;
}
.regatta-results-table thead th {
  font-weight: 700;
  letter-spacing: 0.02em;
  background: var(--results-head);
}
.team-col-head,
.team-cell {
  position: sticky;
  left: 0;
  z-index: 1;
  border-right: 1px solid var(--results-border);
}
.team-col-head {
  background: var(--results-head);
}
.team-cell {
  background: var(--row-sticky-bg, var(--results-sticky));
}
.round-head {
  border-left: 1px solid var(--results-border);
  box-shadow: inset 0 -1px 0 rgba(158, 216, 232, 0.18);
  font-size: 0.86em;
  color: var(--results-accent);
}
.task-head {
  border-left: 1px solid var(--results-border);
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
  color: var(--results-muted);
}
.place-cell {
  color: var(--results-muted);
  font-size: 0.9em;
  font-weight: 700;
}
.stats-place-cell {
  background: var(--results-head);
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
}
.total-cell {
  font-weight: 800;
  font-size: 1.18em;
  background: var(--row-bg, var(--results-total));
}
.score-cell {
  font-weight: 700;
  font-size: 1.08em;
}
.score-cell.score-zero {
  color: var(--results-muted);
  font-weight: 500;
}
.team-row {
  background: var(--row-bg, transparent);
}
.team-row.place-1 {
  --row-bg: var(--results-gold);
  --row-sticky-bg: var(--results-gold-sticky);
}
.team-row.place-1 .prize-badge {
  background: #facc15;
  color: #422006;
}
.team-row.place-2 {
  --row-bg: var(--results-silver);
  --row-sticky-bg: var(--results-silver-sticky);
}
.team-row.place-2 .prize-badge {
  background: #cbd5e1;
  color: #1e293b;
}
.team-row.place-3 {
  --row-bg: var(--results-bronze);
  --row-sticky-bg: var(--results-bronze-sticky);
}
.team-row.place-3 .prize-badge {
  background: #d97706;
  color: #241205;
}
.stats-row > * {
  border-bottom: none;
  border-top: 1px solid var(--results-border);
  background: var(--results-head);
  font-weight: 700;
}
.stats-row .stats-label {
  font-size: 0.72em;
}
.stats-row .stats-cell {
  color: var(--results-accent);
  font-size: 0.9em;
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
  .team-row-move {
    transition: none;
  }
  .task-head.is-new,
  .score-cell.is-new {
    animation: none;
  }
}
</style>
