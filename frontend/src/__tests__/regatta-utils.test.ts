import { describe, expect, it } from 'vitest';
import {
  computePlaces,
  computeRemainingMs,
  defaultRegattaSettings,
  formatClockFromMs,
  normalizeSettings,
  prizeClass,
  resolveClassMode,
  sortedPublishedRounds,
  sortedTeams,
  viewArray,
} from '../../../game-types/regatta/frontend/utils';

describe('regatta utils', () => {
  it('defaults to 4 rounds 10/15/20/15 minutes and score 10', () => {
    const s = defaultRegattaSettings();
    expect(s.round_count).toBe(4);
    expect(s.rounds.map((r) => r.duration_seconds)).toEqual([600, 900, 1200, 900]);
    expect(s.rounds.every((r) => r.max_scores.a === 10 && r.max_scores.g === 10 && r.max_scores.l === 10)).toBe(true);
    expect(normalizeSettings({})).toEqual(s);
  });

  it('resolves exactly one class mode per state', () => {
    expect(resolveClassMode(null)).toBe('waiting');
    expect(resolveClassMode({ round: { status: 'waiting' }, published_rounds: [] })).toBe('waiting');
    expect(resolveClassMode({ round: { status: 'running' }, published_rounds: [] })).toBe('timer');
    expect(resolveClassMode({ round: { status: 'paused' }, published_rounds: [] })).toBe('timer');
    expect(resolveClassMode({ round: { status: 'checking' }, published_rounds: [] })).toBe('timer');
    expect(
      resolveClassMode({ round: { status: 'published' }, published_rounds: [{ number: 1, tasks: [] }] }),
    ).toBe('table');
    expect(
      resolveClassMode({ finished: true, round: { status: 'published' }, published_rounds: [{ number: 1, tasks: [] }] }),
    ).toBe('table');
    expect(resolveClassMode({ finished: true, published_rounds: [] })).toBe('waiting');
  });

  it('computes remaining time from server time and supports paused/checking', () => {
    const base = 1_700_000_000_000;
    const running = { now_ms: base, round: { status: 'running', deadline_ms: base + 65_000 } };
    expect(computeRemainingMs(running, 10_000, 10_000)).toBe(65_000);
    expect(computeRemainingMs(running, 15_000, 10_000)).toBe(60_000);
    expect(computeRemainingMs(running, 100_000, 10_000)).toBe(0);
    expect(formatClockFromMs(65_000)).toBe('1:05');
    expect(formatClockFromMs(0)).toBe('0:00');
    expect(
      computeRemainingMs({ round: { status: 'paused', remaining_ms: 42_000 } }, 100, 0),
    ).toBe(42_000);
    expect(computeRemainingMs({ round: { status: 'checking' } }, 100, 0)).toBe(0);
  });

  it('orders published rounds latest first and tasks A, G, L inside each round', () => {
    const view = {
      published_rounds: [
        {
          number: 1,
          tasks: [
            { id: 'l1', slot: 3 },
            { id: 'a1', slot: 1 },
            { id: 'g1', slot: 2 },
          ],
        },
        {
          number: 2,
          tasks: [
            { id: 'g2', slot: 2 },
            { id: 'l2', slot: 3 },
            { id: 'a2', slot: 1 },
          ],
        },
      ],
    };
    const rounds = sortedPublishedRounds(view);
    expect(rounds.map((r: any) => r.number)).toEqual([2, 1]);
    expect(rounds.flatMap((r: any) => r.tasks.map((t: any) => t.id))).toEqual([
      'a2',
      'g2',
      'l2',
      'a1',
      'g1',
      'l1',
    ]);
  });

  it('sorts teams by total desc then team number asc', () => {
    const teams = [
      { team_id: 'b', team_number: 2, total: 10, scores: {} },
      { team_id: 'c', team_number: 3, total: 15, scores: {} },
      { team_id: 'a', team_number: 1, total: 10, scores: {} },
    ];
    expect(sortedTeams({ teams }).map((t: any) => t.team_id)).toEqual(['c', 'a', 'b']);
  });

  it('normalizes empty Lua object arrays safely', () => {
    expect(viewArray({})).toEqual([]);
    expect(viewArray(null)).toEqual([]);
    expect(viewArray([1, 2])).toEqual([1, 2]);
    expect(sortedPublishedRounds({ published_rounds: {} })).toEqual([]);
    expect(sortedTeams({ teams: {} })).toEqual([]);
  });

  it('computes tied places skipping the next place and prize classes', () => {
    const teams = [
      { team_id: '1', team_number: 1, total: 10, scores: {} },
      { team_id: '2', team_number: 2, total: 10, scores: {} },
      { team_id: '3', team_number: 3, total: 8, scores: {} },
      { team_id: '4', team_number: 4, total: 5, scores: {} },
    ];
    expect(computePlaces(teams, false).map((t) => t.place)).toEqual([undefined, undefined, undefined, undefined]);
    const placed = computePlaces(teams, true);
    expect(placed.map((t) => t.place)).toEqual([1, 1, 3, 4]);
    expect(placed.map((t) => prizeClass(t.place))).toEqual(['place-1', 'place-1', 'place-3', '']);
  });
});
