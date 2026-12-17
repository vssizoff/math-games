export interface RoundSettings {
  number: number;
  duration_seconds: number;
  max_scores: { a: number; g: number; l: number };
}

export interface RegattaSettings {
  schema_version: number;
  round_count: number;
  rounds: RoundSettings[];
}

export const DEFAULT_ROUND_COUNT = 4;
export const DEFAULT_DURATIONS_SECONDS = [600, 900, 1200, 900];
export const DEFAULT_MAX_SCORE = 10;
export const MAX_ROUNDS = 12;

export function defaultRegattaSettings(): RegattaSettings {
  return {
    schema_version: 1,
    round_count: DEFAULT_ROUND_COUNT,
    rounds: Array.from({ length: DEFAULT_ROUND_COUNT }, (_, i) => ({
      number: i + 1,
      duration_seconds: DEFAULT_DURATIONS_SECONDS[i] ?? 900,
      max_scores: { a: DEFAULT_MAX_SCORE, g: DEFAULT_MAX_SCORE, l: DEFAULT_MAX_SCORE },
    })),
  };
}

export function normalizeSettings(input: any): RegattaSettings {
  const defaults = defaultRegattaSettings();
  if (!input || typeof input !== 'object' || Array.isArray(input)) return defaults;
  const rawRounds = Array.isArray(input.rounds) ? input.rounds : [];
  if (rawRounds.length === 0) return defaults;
  const count = clampInt(input.round_count ?? rawRounds.length, 1, MAX_ROUNDS);
  const rounds: RoundSettings[] = [];
  for (let i = 0; i < count; i += 1) {
    const raw = rawRounds[i] || {};
    const fallback = defaults.rounds[i] || {
      number: i + 1,
      duration_seconds: 900,
      max_scores: { a: DEFAULT_MAX_SCORE, g: DEFAULT_MAX_SCORE, l: DEFAULT_MAX_SCORE },
    };
    const ms = raw.max_scores || {};
    rounds.push({
      number: i + 1,
      duration_seconds: clampInt(raw.duration_seconds ?? fallback.duration_seconds, 1, 86400),
      max_scores: {
        a: clampInt(ms.a ?? fallback.max_scores.a, 0, 1000000),
        g: clampInt(ms.g ?? fallback.max_scores.g, 0, 1000000),
        l: clampInt(ms.l ?? fallback.max_scores.l, 0, 1000000),
      },
    });
  }
  return { schema_version: 1, round_count: count, rounds };
}

function clampInt(value: any, min: number, max: number): number {
  const n = Number(value);
  if (!Number.isFinite(n)) return min;
  return Math.min(max, Math.max(min, Math.round(n)));
}

export function formatClockFromMs(ms: number): string {
  const totalSeconds = Math.max(0, Math.ceil(ms / 1000));
  const hours = Math.floor(totalSeconds / 3600);
  const minutes = Math.floor((totalSeconds % 3600) / 60);
  const seconds = totalSeconds % 60;
  const ss = String(seconds).padStart(2, '0');
  if (hours > 0) return `${hours}:${String(minutes).padStart(2, '0')}:${ss}`;
  return `${minutes}:${ss}`;
}

export function computeRemainingMs(view: any, localNowMs: number, fetchedAtLocalMs: number): number {
  const round = view?.round;
  if (!round) return 0;
  if (round.status === 'paused') return Math.max(0, Number(round.remaining_ms || 0));
  if (round.status !== 'running') return 0;
  const serverNow = Number(view?.now_ms || 0) + (localNowMs - fetchedAtLocalMs);
  return Math.max(0, Number(round.deadline_ms || 0) - serverNow);
}

export type ClassMode = 'waiting' | 'timer' | 'table';

export function resolveClassMode(view: any): ClassMode {
  if (!view) return 'waiting';
  const status = view?.round?.status || 'waiting';
  const published = Array.isArray(view?.published_rounds) ? view.published_rounds : [];
  if (view.finished) {
    return published.length > 0 ? 'table' : 'waiting';
  }
  if (status === 'running' || status === 'paused' || status === 'checking') return 'timer';
  if (status === 'published' && published.length > 0) return 'table';
  return 'waiting';
}

export function viewArray<T = any>(value: unknown): T[] {
  return Array.isArray(value) ? (value as T[]) : [];
}

export interface TeamRow {
  team_id: string;
  team_number: number;
  total: number;
  scores: Record<string, number>;
  place?: number;
  active?: boolean;
}

export function sortedPublishedRounds(view: any): any[] {
  const rounds = [...viewArray<any>(view?.published_rounds)];
  rounds.sort((a, b) => Number(b.number) - Number(a.number));
  return rounds.map((round) => ({
    ...round,
    tasks: viewArray<any>(round.tasks).sort((a, b) => Number(a.slot ?? 0) - Number(b.slot ?? 0)),
  }));
}

export function sortedTeams(view: any): TeamRow[] {
  const teams = [...viewArray<TeamRow>(view?.teams)];
  teams.sort((a, b) => {
    const totalDiff = Number(b.total || 0) - Number(a.total || 0);
    if (totalDiff !== 0) return totalDiff;
    return Number(a.team_number || 0) - Number(b.team_number || 0);
  });
  return teams;
}

export function computePlaces(teams: TeamRow[], allPublished: boolean): TeamRow[] {
  if (!allPublished || teams.length === 0) {
    return teams.map((team) => ({ ...team, place: undefined }));
  }
  let prevTotal: number | null = null;
  let prevPlace = 0;
  return teams.map((team, index) => {
    let place: number;
    if (prevTotal !== null && team.total === prevTotal) {
      place = prevPlace;
    } else {
      place = index + 1;
      prevPlace = place;
    }
    prevTotal = team.total;
    return { ...team, place };
  });
}

export function prizeClass(place: number | undefined): string {
  if (place === 1) return 'place-1';
  if (place === 2) return 'place-2';
  if (place === 3) return 'place-3';
  return '';
}

export function prizeLabel(place: number | undefined): string {
  if (place === 1) return '1 место';
  if (place === 2) return '2 место';
  if (place === 3) return '3 место';
  return '';
}

export const TASK_LETTERS = ['А', 'Г', 'Л'];
