import { describe, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import { ref } from 'vue';
import UniversalScoringTab from '@/shared/components/UniversalScoringTab.vue';
import { PRESENTER_CONTEXT_KEY, type PresenterContext } from '@/core/tabs/contracts';
import { resolveTabs } from '@/core/game-types/registry';
import { gameTypes } from '@/generated/game-types';

describe('core presenter tabs', () => {
  it('always puts scoring as the second tab right after game', () => {
    const exampleTabs = resolveTabs(gameTypes['example-game']);
    expect(exampleTabs.map((t) => t.id)).toEqual(['game', 'scoring', 'history', 'presenters', 'settings', 'state', 'rules']);
    expect(exampleTabs[1].title).toBe('Оценивание');
    expect(exampleTabs[1].component).toBeNull();
  });

  it('lets a game type replace the default scoring tab with its own component', () => {
    const regattaTabs = resolveTabs(gameTypes.regatta);
    expect(regattaTabs.map((t) => t.id)).toEqual(['game', 'scoring', 'history', 'presenters', 'settings', 'state']);
    expect(regattaTabs[1].title).toBe('Оценивание');
    expect(regattaTabs[1].component).toBeTruthy();
  });
});

function makeContext() {
  const game = ref<any>({ id: 'g1', name: 'Игра', finished: false, quick_scores: [1, 2, 3], allow_failed: false });
  const acquireLock = vi.fn(async () => ({
    ok: false,
    task_id: 'task-1',
    team_id: 'team-1',
    holder: {
      task_id: 'task-1',
      team_id: 'team-1',
      user_id: 'u2',
      username: 'bob',
      display_name: 'Bob',
      tab_id: 'tab-2',
      acquired_at: new Date().toISOString(),
    },
  }));
  const releaseLock = vi.fn();
  const ctx: PresenterContext = {
    gameId: 'g1',
    tabId: 'tab-1',
    socket: null,
    game,
    view: ref<any>({}),
    revision: ref(1),
    runtimeError: ref<string | null>(null),
    currentUser: ref<any>(null),
    teams: ref<any>([{ id: 'team-1', number: 1, active: true }]),
    groups: ref<any>([{ id: 'group-1', name: 'Группа', position: 0 }]),
    tasks: ref<any>([{ id: 'task-1', title: 'Задача 1', group_id: 'group-1', position: 0, max_score: 10, created_at: '' }]),
    presenters: ref<any>(null),
    events: ref([]),
    locks: ref([]),
    presenceTabs: ref([]),
    connection: ref('connected' as any),
    refreshView: vi.fn(async () => {}),
    refreshData: vi.fn(async () => {}),
    refreshPresenters: vi.fn(async () => {}),
    runAction: vi.fn(async () => ({})),
    createAttempt: vi.fn(async (p: any) => ({
      id: 'attempt-1',
      game_id: 'g1',
      team_id: p.team_id,
      team_number: 1,
      task_id: p.task_id,
      task_title: 'Задача 1',
      group_id: 'group-1',
      presenter_id: 'u1',
      presenter_username: 'alice',
      presenter_display_name: 'Alice',
      score: p.score,
      outcome: p.outcome,
      payload: {},
      action_id: p.action_id,
      created_at: new Date().toISOString(),
    })) as any,
    cancelAttempt: vi.fn(async () => ({})) as any,
    acquireLock: acquireLock as any,
    releaseLock,
    notify: vi.fn(),
  };
  return { ctx, acquireLock };
}

describe('UniversalScoringTab', () => {
  it('renders embedded without a manual lock retry button and retries automatically', async () => {
    vi.useFakeTimers();
    try {
      const { ctx, acquireLock } = makeContext();
      const wrapper = mount(UniversalScoringTab, {
        global: { provide: { [PRESENTER_CONTEXT_KEY as symbol]: ctx } },
      });
      await flushPromises();
      const selects = wrapper.findAll('select');
      await selects[0].setValue('team-1');
      await selects[1].setValue('task-1');
      await flushPromises();
      expect(acquireLock).toHaveBeenCalledTimes(1);
      expect(wrapper.text()).toContain('повторяем автоматически');
      expect(wrapper.text()).not.toContain('Повторить захват блокировки');

      acquireLock.mockResolvedValueOnce({ ok: true, task_id: 'task-1', team_id: 'team-1' } as any);
      await vi.advanceTimersByTimeAsync(1000);
      await flushPromises();
      expect(acquireLock).toHaveBeenCalledTimes(2);
      expect(wrapper.text()).toContain('Блокировка у вас');
      wrapper.unmount();
    } finally {
      vi.useRealTimers();
    }
  });
});
