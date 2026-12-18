import { describe, expect, it, vi, beforeEach } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import { nextTick, ref } from 'vue';
import ResultsTable from '../../../game-types/regatta/frontend/components/ResultsTable.vue';
import ClassView from '../../../game-types/regatta/frontend/Class.vue';
import Presenter from '../../../game-types/regatta/frontend/Presenter.vue';
import Settings from '../../../game-types/regatta/frontend/Settings.vue';
import ScoringTab from '../../../game-types/regatta/frontend/tabs/ScoringTab.vue';
import { PRESENTER_CONTEXT_KEY, type PresenterContext } from '@/core/tabs/contracts';
import { defaultRegattaSettings } from '../../../game-types/regatta/frontend/utils';

vi.mock('@/core/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/core/api')>();
  return {
    ...actual,
    api: {
      ...actual.api,
      history: vi.fn(async () => ({ items: [], total: 0 })),
    },
  };
});

function makeView(overrides: Record<string, any> = {}): any {
  const settings = defaultRegattaSettings();
  return {
    schema_version: 1,
    phase: 'waiting',
    finished: false,
    current_round: 0,
    round_count: 4,
    now_ms: 1_700_000_000_000,
    round: null,
    rounds: settings.rounds.map((r) => ({
      ...r,
      status: 'waiting',
      deadline_ms: 0,
      remaining_ms: 0,
      added_seconds: 0,
      timer_revision: 0,
      published: false,
      published_at_ms: 0,
    })),
    settings,
    tasks: [],
    published_rounds: [],
    teams: [],
    final_places: [],
    all_published: false,
    ...overrides,
  };
}

function makePublishedView(): any {
  const settings = defaultRegattaSettings();
  const tasks = [
    { id: 't-l1', title: 'Л1', label: 'Л1', code: 'Л', round: 1, slot: 3, max_score: 10, results: [], solved: 0, full_score: 0 },
    { id: 't-a1', title: 'А1', label: 'А1', code: 'А', round: 1, slot: 1, max_score: 10, results: [], solved: 2, full_score: 1 },
    { id: 't-g1', title: 'Г1', label: 'Г1', code: 'Г', round: 1, slot: 2, max_score: 10, results: [], solved: 0, full_score: 0 },
    { id: 't-l2', title: 'Л2', label: 'Л2', code: 'Л', round: 2, slot: 3, max_score: 10, results: [], solved: 0, full_score: 0 },
    { id: 't-a2', title: 'А2', label: 'А2', code: 'А', round: 2, slot: 1, max_score: 10, results: [], solved: 1, full_score: 0 },
    { id: 't-g2', title: 'Г2', label: 'Г2', code: 'Г', round: 2, slot: 2, max_score: 10, results: [], solved: 0, full_score: 0 },
  ];
  return makeView({
    phase: 'playing',
    current_round: 2,
    published_rounds: [
      { number: 1, tasks: [tasks[0], tasks[1], tasks[2]] },
      { number: 2, tasks: [tasks[3], tasks[4], tasks[5]] },
    ],
    teams: [
      {
        team_id: 'team-2',
        team_number: 2,
        total: 10,
        scores: { 't-a1': 10, 't-a2': 0 },
      },
      {
        team_id: 'team-1',
        team_number: 1,
        total: 10,
        scores: { 't-a1': 10, 't-a2': 0 },
      },
      {
        team_id: 'team-3',
        team_number: 3,
        total: 5,
        scores: { 't-a1': 5, 't-a2': 0 },
      },
    ],
    tasks,
    round: { ...settings.rounds[1], status: 'published', published: true },
  });
}

describe('ResultsTable', () => {
  it('renders published rounds latest first with A/G/L tasks, sorted teams and stats rows', () => {
    const view = makePublishedView();
    const wrapper = mount(ResultsTable, { props: { view } });
    expect(wrapper.findAll('.task-label').map((n) => n.text())).toEqual(['А2', 'Г2', 'Л2', 'А1', 'Г1', 'Л1']);
    expect(wrapper.findAll('.round-head').map((n) => n.text())).toEqual(['Раунд 2', 'Раунд 1']);
    const rows = wrapper.findAll('tr.team-row');
    expect(rows.map((r) => r.attributes('data-team-id'))).toEqual(['team-1', 'team-2', 'team-3']);
    // Rank, team number, total and six task scores fill each team row.
    expect(rows.map((r) => r.find('.place-cell').text())).toEqual(['1', '1', '3']);
    expect(rows[0].get('th[scope="row"]').text()).toBe('1');
    expect(rows[0].findAll('td')).toHaveLength(8);
    expect(wrapper.find('.task-max').exists()).toBe(false);
    expect(rows[0].find('.total-cell').text()).toBe('10');
    expect(wrapper.find('.regatta-table-meta').text()).toContain('Раундов: 2 из 4');
    expect(wrapper.find('.regatta-table-meta').text()).toContain('Команд: 3');
    expect(wrapper.find('.regatta-table-meta').text()).toContain('Лидеры: Команды 1 и 2 · 10');
    // Latest round columns come first: A2, G2, L2, A1, G1, L1.
    expect(rows[0].findAll('td.score-cell')[3].text()).toBe('10');
    const stats = wrapper.findAll('tr.stats-row');
    expect(stats).toHaveLength(2);
    expect(stats[0].find('.stats-label').text()).toBe('Решили');
    expect(stats[1].find('.stats-label').text()).toBe('Полный балл');
    // Stats rows have no total sum.
    expect(stats[0].findAll('.stats-total-cell')[0].text()).toBe('');
    // First task column is A2 with solved 1; second A1 has solved 2 / full 1.
    const solvedCells = stats[0].findAll('td.score-cell');
    expect(solvedCells.map((c) => c.text())).toEqual(['1', '0', '0', '2', '0', '0']);
    const fullCells = stats[1].findAll('td.score-cell');
    expect(fullCells.map((c) => c.text())).toEqual(['0', '0', '0', '1', '0', '0']);
  });

  it('renders all 13 teams with current places on the class screen', () => {
    const view = makePublishedView();
    view.teams = Array.from({ length: 13 }, (_, i) => ({
      team_id: `team-${i + 1}`,
      team_number: i + 1,
      total: (13 - i) * 10,
      scores: { 't-a1': (13 - i) * 10 },
    }));
    const wrapper = mount(ResultsTable, { props: { view } });
    const rows = wrapper.findAll('tr.team-row');
    expect(rows).toHaveLength(13);
    expect(rows.map((r) => r.find('.place-cell').text())).toEqual(Array.from({ length: 13 }, (_, i) => String(i + 1)));
    expect(rows[12].get('th[scope="row"]').text()).toBe('13');
  });

  it('tolerates empty Lua tables encoded as objects', () => {
    const view = makePublishedView();
    view.all_published = false;
    view.final_places = {};
    view.published_rounds = [view.published_rounds[0]];
    const wrapper = mount(ResultsTable, { props: { view } });
    expect(wrapper.findAll('tr.team-row')).toHaveLength(3);
    expect(wrapper.find('.regatta-results-table').exists()).toBe(true);
  });

  it('highlights final places with ties and keeps highlights on teams across reorder', async () => {
    const view = makePublishedView();
    view.all_published = true;
    view.finished = true;
    view.final_places = [
      { team_id: 'team-1', team_number: 1, place: 1 },
      { team_id: 'team-2', team_number: 2, place: 1 },
      { team_id: 'team-3', team_number: 3, place: 3 },
    ];
    const wrapper = mount(ResultsTable, { props: { view } });
    let rows = wrapper.findAll('tr.team-row');
    expect(rows.map((r) => r.attributes('data-team-id'))).toEqual(['team-1', 'team-2', 'team-3']);
    expect(rows[0].classes()).toContain('place-1');
    expect(rows[1].classes()).toContain('place-1');
    expect(rows[2].classes()).toContain('place-3');
    expect(rows[0].find('.prize-badge').text()).toBe('1 место');
    expect(rows[2].find('.prize-badge').text()).toBe('3 место');

    const updated = JSON.parse(JSON.stringify(view));
    updated.teams = [
      { team_id: 'team-3', team_number: 3, total: 20, scores: { 't-a1': 10, 't-a2': 10 } },
      { team_id: 'team-2', team_number: 2, total: 12, scores: { 't-a1': 10, 't-a2': 2 } },
      { team_id: 'team-1', team_number: 1, total: 10, scores: { 't-a1': 10, 't-a2': 0 } },
    ];
    updated.final_places = [
      { team_id: 'team-3', team_number: 3, place: 1 },
      { team_id: 'team-2', team_number: 2, place: 2 },
      { team_id: 'team-1', team_number: 1, place: 3 },
    ];
    await wrapper.setProps({ view: updated });
    await nextTick();
    rows = wrapper.findAll('tr.team-row');
    expect(rows.map((r) => r.attributes('data-team-id'))).toEqual(['team-3', 'team-2', 'team-1']);
    expect(rows[0].classes()).toContain('place-1');
    expect(rows[1].classes()).toContain('place-2');
    expect(rows[2].classes()).toContain('place-3');
  });

  it('animates newly published round columns from the left and scales on resize', async () => {
    const view = makePublishedView();
    view.published_rounds = [view.published_rounds[0]];
    view.teams = view.teams.map((t: any) => ({ ...t, total: t.scores['t-a1'] || 0 }));
    const wrapper = mount(ResultsTable, { props: { view } });

    const updated = JSON.parse(JSON.stringify(makePublishedView()));
    await wrapper.setProps({ view: updated });
    await nextTick();
    const labels = wrapper.findAll('.task-label').map((n) => n.text());
    expect(labels.slice(0, 3)).toEqual(['А2', 'Г2', 'Л2']);
    const newHeaders = wrapper.findAll('.task-head.is-new');
    expect(newHeaders).toHaveLength(3);
    expect(newHeaders.map((h) => h.find('.task-label').text())).toEqual(['А2', 'Г2', 'Л2']);

    const wrap = wrapper.find('.regatta-table-wrap');
    const el = wrap.element as HTMLElement;
    Object.defineProperty(el, 'clientWidth', { configurable: true, value: 700 });
    window.dispatchEvent(new Event('resize'));
    await nextTick();
    const getFontSize = () => parseFloat(el.style.getPropertyValue('--table-font-size'));
    expect(getFontSize()).toBeGreaterThan(19);

    Object.defineProperty(el, 'clientWidth', { configurable: true, value: 320 });
    window.dispatchEvent(new Event('resize'));
    await nextTick();
    expect(getFontSize()).toBe(19);
  });
});

describe('Regatta Settings', () => {
  it('keeps round settings while editing the count and displays the clamped value on commit', async () => {
    const settings = defaultRegattaSettings();
    const wrapper = mount(Settings, { props: { modelValue: settings } });
    const input = wrapper.get<HTMLInputElement>('.regatta-settings input[type="number"]');

    input.element.value = '';
    await input.trigger('input');
    expect(wrapper.emitted('update:modelValue')).toBeUndefined();
    expect(wrapper.findAll('.regatta-round-card')).toHaveLength(4);

    input.element.value = '15';
    await input.trigger('change');
    const updated = wrapper.emitted('update:modelValue')![0][0] as typeof settings;
    expect(input.element.value).toBe('12');
    expect(updated.round_count).toBe(12);
    expect(updated.rounds.slice(0, 4)).toEqual(settings.rounds);
  });
});

describe('Regatta Class', () => {
  const baseProps = () => ({
    gameId: 'g1',
    game: { id: 'g1', name: 'Регата 2026', type_name: 'Регата' } as any,
    view: makeView(),
    revision: 1,
    events: [],
    wsStatus: 'connected' as const,
  });

  function modes(wrapper: ReturnType<typeof mount>) {
    return {
      waiting: wrapper.find('.regatta-waiting').exists(),
      timer: wrapper.find('.regatta-timer').exists(),
      table: wrapper.find('.regatta-viewport.regatta-results').exists(),
      digits: wrapper.find('[data-testid="regatta-timer"]').exists(),
      timeOut: wrapper.find('[data-testid="regatta-time-out"]').exists(),
      results: wrapper.find('[data-testid="regatta-results-table"]').exists(),
    };
  }

  it('shows exactly one mode for waiting, timer, checking and results states', async () => {
    const wrapper = mount(ClassView, { props: baseProps() });
    expect(wrapper.find('.waiting-title').text()).toBe('Регата 2026');
    expect(wrapper.find('.waiting-status').text()).toBe('Ожидание старта');
    expect(modes(wrapper)).toMatchObject({ waiting: true, timer: false, table: false });

    const base = 1_700_000_000_000;
    const runningView = makeView({
      phase: 'playing',
      current_round: 1,
      now_ms: base,
      round: {
        number: 1,
        duration_seconds: 900,
        status: 'running',
        deadline_ms: base + 65_000,
        remaining_ms: 0,
        added_seconds: 0,
        timer_revision: 1,
        published: false,
        published_at_ms: 0,
      },
    });
    await wrapper.setProps({ view: runningView, revision: 2 });
    await nextTick();
    expect(modes(wrapper)).toMatchObject({ waiting: false, timer: true, digits: true, timeOut: false, results: false });
    expect(wrapper.find('.regatta-timer').text()).toContain('1:05');
    expect(wrapper.find('.regatta-timer').text()).toContain('Раунд 1 из 4');

    const pausedView = { ...runningView, round: { ...runningView.round, status: 'paused', remaining_ms: 42_000 } };
    await wrapper.setProps({ view: pausedView, revision: 3 });
    await nextTick();
    expect(wrapper.find('[data-testid="regatta-pause-label"]').text()).toBe('Пауза');
    expect(wrapper.find('.regatta-timer').text()).toContain('0:42');
    expect(modes(wrapper)).toMatchObject({ timer: true, results: false });

    await wrapper.setProps({ view: { ...pausedView, round: { ...pausedView.round, remaining_ms: 30 * 86400_000 } } });
    const longClock = wrapper.get('[data-testid="regatta-timer"]');
    expect(longClock.text()).toBe('720:00:00');
    expect((longClock.element as HTMLElement).style.getPropertyValue('--clock-length')).toBe('9');

    const checkingView = { ...runningView, round: { ...runningView.round, status: 'checking', deadline_ms: 0 } };
    await wrapper.setProps({ view: checkingView, revision: 4 });
    await nextTick();
    expect(modes(wrapper)).toMatchObject({ timer: true, digits: false, timeOut: true, results: false });
    expect(wrapper.find('[data-testid="regatta-time-out"]').text()).toBe('Время вышло');

    const published = makePublishedView();
    published.round = { ...published.round, status: 'published', published: true };
    await wrapper.setProps({ view: published, revision: 5 });
    await nextTick();
    expect(modes(wrapper)).toMatchObject({ waiting: false, timer: false, table: true, results: true, timeOut: false });
  });

  it('never shows the table before publish and keeps the final table after finish', async () => {
    const base = 1_700_000_000_000;
    const runningView = makeView({
      phase: 'playing',
      current_round: 1,
      now_ms: base,
      round: {
        number: 1,
        duration_seconds: 60,
        status: 'running',
        deadline_ms: base + 60_000,
        remaining_ms: 0,
        added_seconds: 0,
        timer_revision: 1,
        published: false,
        published_at_ms: 0,
      },
    });
    const wrapper = mount(ClassView, { props: { ...baseProps(), view: runningView, revision: 2 } });
    expect(wrapper.find('[data-testid="regatta-results-table"]').exists()).toBe(false);
    // Local countdown reaching zero shows "Время вышло" while waiting for server timer.
    const expiredView = { ...runningView, round: { ...runningView.round, deadline_ms: base - 1 } };
    await wrapper.setProps({ view: expiredView, revision: 3 });
    await nextTick();
    expect(wrapper.find('[data-testid="regatta-time-out"]').exists()).toBe(true);
    expect(wrapper.find('[data-testid="regatta-timer"]').exists()).toBe(false);

    const published = makePublishedView();
    published.all_published = true;
    published.finished = false;
    published.phase = 'playing';
    published.round = { ...published.round, status: 'published', published: true };
    published.final_places = [
      { team_id: 'team-1', team_number: 1, place: 1 },
      { team_id: 'team-2', team_number: 2, place: 1 },
      { team_id: 'team-3', team_number: 3, place: 3 },
    ];
    await wrapper.setProps({ view: published, revision: 4 });
    await nextTick();
    expect(wrapper.find('[data-testid="regatta-results-table"]').exists()).toBe(true);
    expect(wrapper.find('.results-title').text()).toBe('Итоги');
    expect(wrapper.find('.team-row.place-1').exists()).toBe(true);

    const finished = { ...published, finished: true, phase: 'finished' };
    await wrapper.setProps({ view: finished, revision: 5 });
    await nextTick();
    expect(wrapper.find('[data-testid="regatta-results-table"]').exists()).toBe(true);
    expect(wrapper.find('[data-testid="regatta-time-out"]').exists()).toBe(false);
    expect(wrapper.find('.regatta-timer').exists()).toBe(false);
    expect(wrapper.find('.team-row.place-1').exists()).toBe(true);
  });
});

function makePresenterCtx(view: any, overrides: Partial<PresenterContext> = {}) {
  const viewRef = ref<any>(view);
  const gameRef = ref<any>({ id: 'g1', name: 'Регата', finished: false, quick_scores: [1, 2, 3, 5, 10] });
  const revision = ref(1);
  const teams = ref([
    { id: 'team-1', number: 1, active: true },
    { id: 'team-2', number: 2, active: true },
    { id: 'team-3', number: 3, active: false },
  ]);
  const tasks = ref([
    { id: 'task-a1', title: 'А1', group_id: 'g', position: 0, max_score: 10, created_at: '' },
    { id: 'task-g1', title: 'Г1', group_id: 'g', position: 1, max_score: 10, created_at: '' },
  ]);
  const runAction = vi.fn(async () => ({}));
  const createAttempt: any = vi.fn(async (p: any) => ({
    id: 'attempt-1',
    game_id: 'g1',
    team_id: p.team_id,
    team_number: 2,
    task_id: p.task_id,
    task_title: 'А1',
    group_id: 'g',
    presenter_id: 'u1',
    presenter_username: 'alice',
    presenter_display_name: 'Alice',
    score: p.score,
    outcome: 'scored',
    payload: {},
    action_id: p.action_id,
    created_at: new Date().toISOString(),
  }));
  const cancelAttempt: any = vi.fn(async () => ({}));
  const acquireLock: any = vi.fn(async () => ({ ok: true, task_id: "", team_id: "" }));
  const releaseLock = vi.fn();
  const ctx: PresenterContext = {
    gameId: 'g1',
    tabId: 'tab-1',
    socket: null,
    game: gameRef,
    view: viewRef,
    revision,
    runtimeError: ref<string | null>(null),
    currentUser: ref<any>(null),
    teams,
    groups: ref([]),
    tasks,
    presenters: ref<any>(null),
    events: ref([]),
    locks: ref([]),
    presenceTabs: ref([]),
    connection: ref('connected' as any),
    refreshView: vi.fn(async () => {}),
    refreshData: vi.fn(async () => {}),
    refreshPresenters: vi.fn(async () => {}),
    runAction,
    createAttempt,
    cancelAttempt,
    acquireLock,
    releaseLock,
    notify: vi.fn(),
    ...overrides,
  };
  return { ctx, viewRef, gameRef, runAction, createAttempt, cancelAttempt, acquireLock, releaseLock };
}

function actionList(enabled: Record<string, boolean>) {
  return Object.entries(enabled).map(([type, on]) => ({ type, title: type, enabled: on }));
}

describe('Regatta Presenter', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('shows round state, countdown and state-gated actions', async () => {
    const base = 1_700_000_000_000;
    const view = makeView({
      phase: 'playing',
      current_round: 1,
      now_ms: base,
      round: {
        number: 1,
        duration_seconds: 900,
        status: 'running',
        deadline_ms: base + 125_000,
        remaining_ms: 0,
        added_seconds: 0,
        timer_revision: 2,
        published: false,
        published_at_ms: 0,
      },
      actions: actionList({
        'round.start': false,
        'round.next': false,
        'round.pause': true,
        'round.resume': false,
        'round.extend': true,
        'round.finish': true,
        'round.publish_results': false,
      }),
    });
    const { ctx, runAction } = makePresenterCtx(view);
    const wrapper = mount(Presenter, { global: { provide: { [PRESENTER_CONTEXT_KEY as symbol]: ctx } } });
    await flushPromises();
    expect(wrapper.text()).toContain('Раунд 1 из 4');
    expect(wrapper.text()).toContain('Раунд идёт');
    expect(wrapper.text()).toContain('2:05');
    expect(wrapper.text()).toContain('Длительность: 15 мин');

    const btn = (name: string) => wrapper.find(`[data-action="${name}"]`);
    expect(btn('start').attributes('disabled')).toBeDefined();
    expect(btn('start').isVisible()).toBe(false);
    expect(btn('pause').attributes('disabled')).toBeUndefined();
    expect(btn('pause').isVisible()).toBe(true);
    expect(btn('resume').attributes('disabled')).toBeDefined();
    expect(btn('finish').attributes('disabled')).toBeUndefined();
    expect(btn('publish').attributes('disabled')).toBeDefined();
    expect(btn('extend-1').attributes('disabled')).toBeUndefined();

    await btn('pause').trigger('click');
    expect(runAction).toHaveBeenCalledWith('round.pause', {});
    await btn('extend-2').trigger('click');
    expect(runAction).toHaveBeenCalledWith('round.extend', { minutes: 2 });

    // Extend custom input.
    await wrapper.find('.regatta-extend-input').setValue(7);
    await wrapper.get('.regatta-custom-extension').trigger('submit');
    expect(runAction).toHaveBeenCalledWith('round.extend', { minutes: 7 });

    // Finish requires confirmation.
    await btn('finish').trigger('click');
    expect(runAction).not.toHaveBeenCalledWith('round.finish', {});
    expect(wrapper.text()).toContain('Завершить раунд досрочно?');
    const confirmBtn = wrapper.findAll('.modal-footer button').find((b) => b.text().includes('Завершить раунд'));
    expect(confirmBtn).toBeTruthy();
    await confirmBtn!.trigger('click');
    await flushPromises();
    expect(runAction).toHaveBeenCalledWith('round.finish', {});
  });

  it('offers next round only after publish and publish only in checking', async () => {
    const checkingView = makeView({
      phase: 'playing',
      current_round: 1,
      round: {
        number: 1,
        duration_seconds: 900,
        status: 'checking',
        deadline_ms: 0,
        remaining_ms: 0,
        added_seconds: 0,
        timer_revision: 3,
        published: false,
        published_at_ms: 0,
      },
      actions: actionList({
        'round.start': false,
        'round.next': false,
        'round.pause': false,
        'round.resume': false,
        'round.extend': true,
        'round.finish': false,
        'round.publish_results': true,
      }),
    });
    const { ctx, runAction } = makePresenterCtx(checkingView);
    const wrapper = mount(Presenter, { global: { provide: { [PRESENTER_CONTEXT_KEY as symbol]: ctx } } });
    await flushPromises();
    expect(wrapper.find('[data-action="publish"]').attributes('disabled')).toBeUndefined();
    expect(wrapper.find('[data-action="start"]').attributes('disabled')).toBeDefined();
    expect(wrapper.find('[data-action="extend-1"]').attributes('disabled')).toBeUndefined();
    await wrapper.find('[data-action="publish"]').trigger('click');
    expect(runAction).toHaveBeenCalledWith('round.publish_results', { round: 1 });

    const publishedView = makeView({
      phase: 'playing',
      current_round: 1,
      next_round: 2,
      round: {
        number: 1,
        duration_seconds: 900,
        status: 'published',
        deadline_ms: 0,
        remaining_ms: 0,
        added_seconds: 0,
        timer_revision: 4,
        published: true,
        published_at_ms: 1_700_000_000_000,
      },
      actions: actionList({
        'round.start': false,
        'round.next': true,
        'round.pause': false,
        'round.resume': false,
        'round.extend': false,
        'round.finish': false,
        'round.publish_results': false,
      }),
    });
    const ctx2 = makePresenterCtx(publishedView);
    const wrapper2 = mount(Presenter, { global: { provide: { [PRESENTER_CONTEXT_KEY as symbol]: ctx2.ctx } } });
    await flushPromises();
    expect(wrapper2.find('[data-action="start"]').text()).toBe('Начать следующий раунд');
    expect(wrapper2.find('[data-action="publish"]').attributes('disabled')).toBeDefined();
    expect(wrapper2.find('[data-action="extend-1"]').attributes('disabled')).toBeDefined();
    await wrapper2.find('[data-action="start"]').trigger('click');
    expect(ctx2.runAction).toHaveBeenCalledWith('round.next', { round: 2 });
  });

  it('uses standard core attempts with locks and validates score input', async () => {
    const checkingView = makeView({
      phase: 'playing',
      current_round: 1,
      rounds: [{ ...defaultRegattaSettings().rounds[0], status: 'checking', published: false }],
      round: {
        number: 1,
        duration_seconds: 900,
        status: 'checking',
        deadline_ms: 0,
        remaining_ms: 0,
        added_seconds: 0,
        timer_revision: 1,
        published: false,
        published_at_ms: 0,
      },
      tasks: [
        { id: 'task-a1', title: 'А1', label: 'А1', round: 1, slot: 1, max_score: 10 },
        { id: 'task-g1', title: 'Г1', label: 'Г1', round: 1, slot: 2, max_score: 10 },
      ],
      actions: actionList({ 'round.extend': true }),
    });
    const { ctx, acquireLock, createAttempt, releaseLock } = makePresenterCtx(checkingView);
    const wrapper = mount(ScoringTab, { global: { provide: { [PRESENTER_CONTEXT_KEY as symbol]: ctx } } });
    await flushPromises();

    // Waiting teams/tasks selection: only active teams 1 and 2 are shown.
    expect(wrapper.findAll('.regatta-team-buttons button').map((b) => b.text())).toEqual(['№1', '№2']);
    expect(wrapper.find('[data-action="submit-attempt"]').attributes('disabled')).toBeDefined();
    expect(wrapper.find('[data-task-label="А1"]').attributes('disabled')).toBeUndefined();

    await wrapper.find('[data-team-number="2"]').trigger('click');
    await wrapper.find('[data-task-label="А1"]').trigger('click');
    await flushPromises();
    expect(acquireLock).toHaveBeenCalledWith('task-a1', 'team-2');
    expect(wrapper.text()).toContain('Блокировка у вас');

    const input = wrapper.find('[data-testid="regatta-score-input"]');
    await input.setValue(11);
    await wrapper.find('[data-action="submit-attempt"]').trigger('click');
    expect(createAttempt).not.toHaveBeenCalled();
    expect(wrapper.text()).toContain('Введите целое число от 0 до 10');

    await input.setValue(7);
    await wrapper.find('[data-action="submit-attempt"]').trigger('click');
    await flushPromises();
    expect(createAttempt).toHaveBeenCalledTimes(1);
    expect(createAttempt.mock.calls[0][0]).toMatchObject({
      team_id: 'team-2',
      task_id: 'task-a1',
      score: 7,
      outcome: 'scored',
    });
    expect(releaseLock).toHaveBeenCalledWith('task-a1', 'team-2');
  });

  it('retries lock acquisition automatically without a manual retry button', async () => {
    vi.useFakeTimers();
    try {
      const checkingView = makeView({
        phase: 'playing',
        current_round: 1,
        rounds: [{ ...defaultRegattaSettings().rounds[0], status: 'checking', published: false }],
        round: {
          number: 1,
          duration_seconds: 900,
          status: 'checking',
          deadline_ms: 0,
          remaining_ms: 0,
          added_seconds: 0,
          timer_revision: 1,
          published: false,
          published_at_ms: 0,
        },
        tasks: [{ id: 'task-a1', title: 'А1', label: 'А1', round: 1, slot: 1, max_score: 10 }],
      });
      const holder = {
        task_id: 'task-a1',
        team_id: 'team-2',
        user_id: 'u2',
        username: 'bob',
        display_name: 'Bob',
        tab_id: 'tab-2',
        acquired_at: new Date().toISOString(),
      };
      const acquireLock = vi
        .fn()
        .mockResolvedValueOnce({ ok: false, holder })
        .mockResolvedValueOnce({ ok: true, task_id: '', team_id: '' });
      const { ctx } = makePresenterCtx(checkingView, { acquireLock: acquireLock as any });
      const wrapper = mount(ScoringTab, { global: { provide: { [PRESENTER_CONTEXT_KEY as symbol]: ctx } } });
      await flushPromises();
      await wrapper.find('[data-team-number="2"]').trigger('click');
      await wrapper.find('[data-task-label="А1"]').trigger('click');
      await flushPromises();
      expect(acquireLock).toHaveBeenCalledTimes(1);
      expect(wrapper.text()).toContain('повторяем автоматически');
      expect(wrapper.text()).not.toContain('Повторить захват блокировки');

      await vi.advanceTimersByTimeAsync(1000);
      await flushPromises();
      expect(acquireLock).toHaveBeenCalledTimes(2);
      expect(wrapper.text()).toContain('Блокировка у вас');
      wrapper.unmount();
    } finally {
      vi.useRealTimers();
    }
  });

  it('disables regatta actions and scoring after the game is finished', async () => {
    const view = makeView({
      phase: 'finished',
      finished: true,
      all_published: true,
      actions: actionList({
        'round.start': false,
        'round.next': false,
        'round.pause': false,
        'round.resume': false,
        'round.extend': false,
        'round.finish': false,
        'round.publish_results': false,
      }),
    });
    const { ctx, gameRef } = makePresenterCtx(view);
    gameRef.value.finished = true;
    const wrapper = mount(Presenter, { global: { provide: { [PRESENTER_CONTEXT_KEY as symbol]: ctx } } });
    const scoring = mount(ScoringTab, { global: { provide: { [PRESENTER_CONTEXT_KEY as symbol]: ctx } } });
    await flushPromises();
    expect(wrapper.text()).toContain('Игра завершена');
    expect(wrapper.find('[data-action="start"]').attributes('disabled')).toBeDefined();
    expect(scoring.find('[data-action="submit-attempt"]').attributes('disabled')).toBeDefined();
    expect(scoring.find('[data-testid="regatta-score-input"]').attributes('disabled')).toBeDefined();
  });

  it('keeps final results and scoring editable after the last publish until game finish', async () => {
    const settings = defaultRegattaSettings();
    const publishedRound = {
      ...settings.rounds[0],
      status: 'published',
      deadline_ms: 0,
      remaining_ms: 0,
      added_seconds: 0,
      timer_revision: 2,
      published: true,
      published_at_ms: 1_700_000_100_000,
    };
    const view = makeView({
      phase: 'playing',
      finished: false,
      all_published: true,
      current_round: 1,
      round_count: 1,
      round: publishedRound,
      rounds: [publishedRound],
      published_rounds: [{ number: 1, tasks: [] }],
      final_places: [
        { team_id: 'team-1', team_number: 1, place: 1 },
        { team_id: 'team-2', team_number: 2, place: 2 },
      ],
      actions: actionList({
        'round.start': false,
        'round.next': false,
        'round.pause': false,
        'round.resume': false,
        'round.extend': false,
        'round.finish': false,
        'round.publish_results': false,
      }),
    });
    view.tasks = [{ id: 'task-a1', title: 'А1', label: 'А1', round: 1, slot: 1, max_score: 10 }];
    const { ctx } = makePresenterCtx(view, {
      tasks: ref([
        { id: 'task-a1', title: 'А1', group_id: 'g', position: 0, max_score: 10, created_at: '' },
      ]) as any,
    });
    const presenter = mount(Presenter, { global: { provide: { [PRESENTER_CONTEXT_KEY as symbol]: ctx } } });
    const scoring = mount(ScoringTab, { global: { provide: { [PRESENTER_CONTEXT_KEY as symbol]: ctx } } });
    await flushPromises();
    expect(presenter.text()).toContain('Итоговая таблица');
    expect(presenter.text()).not.toContain('Игра завершена — изменения недоступны');
    await scoring.find('[data-team-number="1"]').trigger('click');
    await scoring.find('[data-task-label="А1"]').trigger('click');
    await flushPromises();
    expect(scoring.text()).not.toContain('Игра завершена — изменения недоступны');
    expect(scoring.find('[data-testid="regatta-score-input"]').attributes('disabled')).toBeUndefined();
  });
});
