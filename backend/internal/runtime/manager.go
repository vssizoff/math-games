package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"mathgames/backend/internal/gametypes"
	"mathgames/backend/internal/luaengine"
)

var (
	ErrGameFinished     = errors.New("game is finished")
	ErrRevisionConflict = errors.New("state revision conflict")
	ErrNotRunning       = errors.New("game runtime is not running")
	ErrShuttingDown     = errors.New("runtime is shutting down")
)

// RuntimeUnavailableError means the Lua runtime of a game failed to restore or
// is not initialized. State in the database is preserved.
type RuntimeUnavailableError struct {
	Message string
}

func (e *RuntimeUnavailableError) Error() string { return "runtime unavailable: " + e.Message }

// Manager owns one actor goroutine (and one Lua state) per game.
type Manager struct {
	db           Querier
	types        *gametypes.Registry
	limits       luaengine.Limits
	logger       *slog.Logger
	timers       *Scheduler
	notifyOutbox func()

	mu     sync.Mutex
	actors map[uuid.UUID]*actor
	closed bool
	wg     sync.WaitGroup
}

func NewManager(db Querier, types *gametypes.Registry, limits luaengine.Limits, logger *slog.Logger, notifyOutbox func()) *Manager {
	if notifyOutbox == nil {
		notifyOutbox = func() {}
	}
	m := &Manager{
		db:           db,
		types:        types,
		limits:       limits,
		logger:       logger,
		notifyOutbox: notifyOutbox,
		actors:       map[uuid.UUID]*actor{},
	}
	m.timers = NewScheduler(limits.MaxTimers, logger, m.enqueueTimer)
	return m
}

// SetNotifyOutbox allows wiring the outbox notifier after construction.
func (m *Manager) SetNotifyOutbox(fn func()) {
	if fn != nil {
		m.notifyOutbox = fn
	}
}

type job struct {
	ctx  context.Context
	fn   func(ctx context.Context, s *Session) error
	done chan error
}

type actor struct {
	m        *Manager
	gameID   uuid.UUID
	jobs     chan *job
	stop     chan struct{}
	done     chan struct{}
	stopOnce sync.Once
	engine   *luaengine.Engine
	manifest *gametypes.Manifest
}

func (a *actor) closeEngine() {
	if a.engine != nil {
		a.engine.Close()
		a.engine = nil
	}
}

func (m *Manager) newActor(gameID uuid.UUID) *actor {
	a := &actor{
		m:      m,
		gameID: gameID,
		jobs:   make(chan *job, 64),
		stop:   make(chan struct{}),
		done:   make(chan struct{}),
	}
	m.wg.Add(1)
	go a.loop()
	return a
}

func (a *actor) loop() {
	defer a.m.wg.Done()
	defer close(a.done)
	defer a.closeEngine()
	for {
		select {
		case <-a.stop:
			a.drainJobs(ErrShuttingDown)
			return
		case j := <-a.jobs:
			select {
			case <-a.stop:
				a.drainJobs(ErrShuttingDown)
				return
			default:
			}
			a.runJob(j)
		}
	}
}

func (a *actor) drainJobs(reason error) {
	for {
		select {
		case j := <-a.jobs:
			if j.done != nil {
				j.done <- reason
			}
		default:
			return
		}
	}
}

func (a *actor) runJob(j *job) {
	if j.ctx.Err() != nil {
		if j.done != nil {
			j.done <- j.ctx.Err()
		}
		return
	}
	execCtx, cancel := context.WithTimeout(context.WithoutCancel(j.ctx), 30*time.Second)
	defer cancel()
	err := func() (err error) {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("panic in game job: %v", r)
			}
		}()
		return j.fn(execCtx, &Session{m: a.m, a: a})
	}()
	if err != nil && j.done == nil {
		a.m.logger.Error("background game job failed", "game_id", a.gameID, "error", err.Error())
	}
	if j.done != nil {
		j.done <- err
	}
}

// RegisterActor installs a freshly created engine for a new game and starts its actor.
func (m *Manager) RegisterActor(gameID uuid.UUID, engine *luaengine.Engine, manifest *gametypes.Manifest) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ErrShuttingDown
	}
	if _, ok := m.actors[gameID]; ok {
		return fmt.Errorf("actor for game %s already exists", gameID)
	}
	a := m.newActor(gameID)
	a.engine = engine
	a.manifest = manifest
	m.actors[gameID] = a
	return nil
}

func (m *Manager) ensureActorLocked(gameID uuid.UUID) *actor {
	if a, ok := m.actors[gameID]; ok {
		return a
	}
	a := m.newActor(gameID)
	m.actors[gameID] = a
	return a
}

func (m *Manager) getActor(gameID uuid.UUID) (*actor, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, ErrShuttingDown
	}
	a, ok := m.actors[gameID]
	if !ok {
		return nil, ErrNotRunning
	}
	return a, nil
}

// Submit enqueues fn into the actor queue of the game and waits for completion.
// fn runs on the actor goroutine and may call Session.Execute / Session.View.
func (m *Manager) Submit(ctx context.Context, gameID uuid.UUID, fn func(ctx context.Context, s *Session) error) error {
	a, err := m.getActor(gameID)
	if err != nil {
		return err
	}
	done := make(chan error, 1)
	j := &job{ctx: ctx, fn: fn, done: done}
	select {
	case a.jobs <- j:
	case <-a.stop:
		return ErrShuttingDown
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// View runs a read-only Lua callback (get_class_view / get_presenter_view).
func (m *Manager) View(ctx context.Context, gameID uuid.UUID, callback string, optional bool) (*ExecuteResult, error) {
	var out *ExecuteResult
	err := m.Submit(ctx, gameID, func(ctx context.Context, s *Session) error {
		res, err := s.Execute(ctx, ExecuteOptions{Callback: callback, View: true, Optional: optional, AllowFinished: true})
		if err != nil {
			return err
		}
		out = res
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// RetryRuntime recreates the Lua state and re-runs on_restore for a game.
func (m *Manager) RetryRuntime(ctx context.Context, gameID uuid.UUID) error {
	return m.Submit(ctx, gameID, func(ctx context.Context, s *Session) error {
		return s.restore(ctx)
	})
}

// RestoreAll registers actors for all persisted games and runs on_restore for each.
// It blocks until all restores have finished. Errors are logged and stored per game.
func (m *Manager) RestoreAll(ctx context.Context) {
	rows, err := m.db.Query(ctx, `SELECT id FROM games ORDER BY created_at`)
	if err != nil {
		m.logger.Error("restore: list games failed", "error", err.Error())
		return
	}
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			m.logger.Error("restore: scan game id failed", "error", err.Error())
			return
		}
		ids = append(ids, id)
	}
	rows.Close()
	if rows.Err() != nil {
		m.logger.Error("restore: iterate games failed", "error", rows.Err().Error())
		return
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	var actors []*actor
	for _, id := range ids {
		a := m.ensureActorLocked(id)
		actors = append(actors, a)
	}
	m.mu.Unlock()

	var wg sync.WaitGroup
	for _, a := range actors {
		wg.Add(1)
		go func(a *actor) {
			defer wg.Done()
			if err := m.Submit(ctx, a.gameID, func(ctx context.Context, s *Session) error {
				return s.restore(ctx)
			}); err != nil {
				m.logger.Error("restore game failed", "game_id", a.gameID, "error", err.Error())
			}
		}(a)
	}
	wg.Wait()
}

// RemoveGame stops and drops the actor of a game and cancels all its timers.
// It waits until the actor goroutine has exited so no runtime job can write to
// the database after the game is deleted.
func (m *Manager) RemoveGame(ctx context.Context, gameID uuid.UUID) error {
	m.mu.Lock()
	a, ok := m.actors[gameID]
	if ok {
		delete(m.actors, gameID)
	}
	m.mu.Unlock()
	m.timers.RemoveGame(gameID)
	if !ok {
		return nil
	}
	a.stopOnce.Do(func() { close(a.stop) })
	select {
	case <-a.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Shutdown stops all actors and timers. Running jobs are allowed to finish.
func (m *Manager) Shutdown() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	actors := make([]*actor, 0, len(m.actors))
	for _, a := range m.actors {
		actors = append(actors, a)
	}
	m.mu.Unlock()
	m.timers.StopAll()
	for _, a := range actors {
		a.stopOnce.Do(func() { close(a.stop) })
	}
	m.wg.Wait()
}

// Session is scoped to one actor goroutine and gives jobs access to the game's Lua engine.
type Session struct {
	m *Manager
	a *actor
}

func (s *Session) GameID() uuid.UUID             { return s.a.gameID }
func (s *Session) Manifest() *gametypes.Manifest { return s.a.manifest }

// HasCallback reports whether the loaded Lua package defines the callback.
func (s *Session) HasCallback(name string) bool {
	return s.a.engine != nil && s.a.engine.HasCallback(name)
}

// ApplyTimers schedules committed timer operations for a game.
func (m *Manager) ApplyTimers(gameID uuid.UUID, ops []luaengine.TimerOp) {
	m.timers.Apply(gameID, ops)
}

// ExecuteOptions controls one staged Lua execution + atomic commit.
type ExecuteOptions struct {
	Callback         string
	Args             []any
	Optional         bool
	View             bool
	AllowFinished    bool
	AllowSettingsSet bool
	// Finish marks the game finished when the transaction commits.
	Finish  bool
	ActorID *uuid.UUID
	// Commit runs inside the SQL transaction after Lua succeeded and the games
	// row was updated. Use the writer to append core events and write domain data.
	Commit func(ctx context.Context, tx pgx.Tx, w *TxWriter, cur *GameRow, res *luaengine.Result) error
}

// ExecuteResult is returned by Session.Execute and Session.View.
type ExecuteResult struct {
	Value           any
	Game            *GameRow
	Revision        int64
	BaseRevision    int64
	StateChanged    bool
	SettingsChanged bool
	FinishedChanged bool
	Lua             *luaengine.Result
}

// Execute runs the Lua callback in the actor goroutine, then commits staged
// effects and domain changes in a short SQL transaction.
func (s *Session) Execute(ctx context.Context, opts ExecuteOptions) (*ExecuteResult, error) {
	return s.execute(ctx, opts, false)
}

// View runs a view callback; staged mutations are discarded.
func (s *Session) View(ctx context.Context, callback string, optional bool) (*ExecuteResult, error) {
	return s.Execute(ctx, ExecuteOptions{Callback: callback, View: true, Optional: optional, AllowFinished: true})
}

func (s *Session) execute(ctx context.Context, opts ExecuteOptions, restoring bool) (*ExecuteResult, error) {
	db := s.m.db
	now := time.Now().UTC()
	gr, err := LoadGameRow(ctx, db, s.a.gameID)
	if err != nil {
		return nil, err
	}
	if !restoring {
		if gr.RuntimeError != nil {
			return nil, &RuntimeUnavailableError{Message: *gr.RuntimeError}
		}
		if s.a.engine == nil || s.a.manifest == nil {
			return nil, &RuntimeUnavailableError{Message: "runtime не инициализирован"}
		}
	} else if s.a.engine == nil || s.a.manifest == nil {
		return nil, &RuntimeUnavailableError{Message: "runtime не инициализирован"}
	}
	if gr.Finished && !opts.AllowFinished && !opts.View && !opts.Finish {
		return nil, ErrGameFinished
	}

	teams, tasks, groups, attempts, err := loadReadOnlyData(ctx, db, s.a.gameID)
	if err != nil {
		return nil, err
	}
	in := luaengine.Input{
		BaseRevision: gr.Revision,
		State:        gr.PluginState,
		Settings:     gr.Settings,
		Finished:     gr.Finished,
		Teams:        teams,
		Tasks:        tasks,
		Groups:       groups,
		Attempts:     attempts,
		Now:          now,
	}
	lr, callErr := s.a.engine.Call(ctx, opts.Callback, in, opts.Args, luaengine.CallOptions{
		View:             opts.View,
		Optional:         opts.Optional,
		AllowSettingsSet: opts.AllowSettingsSet,
	})
	typeID := s.a.manifest.ID
	logLuaLogs(s.m.logger, lr, s.a.gameID, typeID, opts.Callback, opts.ActorID)
	if callErr != nil {
		var biz *luaengine.BusinessError
		if !errors.As(callErr, &biz) {
			s.m.logger.Error("lua callback failed", "game_id", s.a.gameID, "type_id", typeID, "callback", opts.Callback, "error", callErr.Error())
		}
		return nil, callErr
	}

	if opts.View {
		return &ExecuteResult{
			Value:        lr.Value,
			Game:         gr,
			Revision:     gr.Revision,
			BaseRevision: gr.Revision,
			Lua:          lr,
		}, nil
	}

	if err := s.m.timers.ValidateApply(s.a.gameID, lr.Timers); err != nil {
		te := &luaengine.TechnicalError{Callback: opts.Callback, Message: err.Error()}
		s.m.logger.Error("lua timer limit exceeded", "game_id", s.a.gameID, "callback", opts.Callback)
		return nil, te
	}

	tx, err := db.(interface {
		Begin(context.Context) (pgx.Tx, error)
	}).Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var curFinished bool
	var curRev int64
	var curErr *string
	if err := tx.QueryRow(ctx, `SELECT finished, state_revision, runtime_error FROM games WHERE id = $1 FOR UPDATE`, s.a.gameID).
		Scan(&curFinished, &curRev, &curErr); err != nil {
		return nil, fmt.Errorf("lock game: %w", err)
	}
	if curErr != nil {
		return nil, &RuntimeUnavailableError{Message: *curErr}
	}
	if curRev != lr.BaseRevision || curFinished != gr.Finished {
		return nil, ErrRevisionConflict
	}

	newFinished := curFinished || lr.Finished || opts.Finish
	finishedChanged := newFinished != curFinished
	stateChanged := lr.StateChanged
	settingsChanged := lr.SettingsChanged
	rev := curRev
	if stateChanged || settingsChanged || finishedChanged {
		rev = curRev + 1
	}
	stateArg := "{}"
	if stateChanged {
		stateArg = string(lr.State)
	}
	settingsArg := "{}"
	if settingsChanged {
		settingsArg = string(lr.Settings)
	}
	cmd, err := tx.Exec(ctx, `
		UPDATE games SET
			plugin_state = CASE WHEN $2 THEN $3::jsonb ELSE plugin_state END,
			settings = CASE WHEN $4 THEN $5::jsonb ELSE settings END,
			finished = $6,
			finished_at = CASE WHEN $6 AND finished_at IS NULL THEN now() ELSE finished_at END,
			logic_version = $7,
			state_revision = $8,
			updated_at = now()
		WHERE id = $1 AND state_revision = $9 AND finished = $10`,
		s.a.gameID, stateChanged, stateArg, settingsChanged, settingsArg, newFinished, s.a.manifest.Version, rev, curRev, curFinished)
	if err != nil {
		return nil, fmt.Errorf("update game: %w", err)
	}
	if cmd.RowsAffected() != 1 {
		return nil, ErrRevisionConflict
	}

	w, err := NewTxWriter(ctx, tx, s.a.gameID, rev, now)
	if err != nil {
		return nil, err
	}
	if opts.Commit != nil {
		if err := opts.Commit(ctx, tx, w, gr, lr); err != nil {
			return nil, err
		}
	}
	for _, ev := range lr.Events {
		if _, err := w.AddEvent(ctx, "lua", ev.Type, ev.Audience, ev.Data, opts.ActorID); err != nil {
			return nil, err
		}
	}
	if finishedChanged {
		if _, err := w.AddEvent(ctx, "core", "game.finished", "public", []byte(`{"finished":true}`), opts.ActorID); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit: %w", err)
	}

	// Post-commit effects: timers and outbox notification.
	s.m.timers.Apply(s.a.gameID, lr.Timers)
	if w.HasOutbox {
		s.m.notifyOutbox()
	}

	updated := *gr
	updated.Revision = rev
	updated.LogicVersion = s.a.manifest.Version
	updated.Finished = newFinished
	if stateChanged {
		updated.PluginState = lr.State
	}
	if settingsChanged {
		updated.Settings = lr.Settings
	}
	updated.RuntimeError = nil
	updated.RuntimeErrorAt = nil
	return &ExecuteResult{
		Value:           lr.Value,
		Game:            &updated,
		Revision:        rev,
		BaseRevision:    curRev,
		StateChanged:    stateChanged,
		SettingsChanged: settingsChanged,
		FinishedChanged: finishedChanged,
		Lua:             lr,
	}, nil
}

// restore (re)creates the Lua engine and runs on_restore. Must run on the actor goroutine.
func (s *Session) restore(ctx context.Context) error {
	m := s.m
	gr, err := LoadGameRow(ctx, m.db, s.a.gameID)
	if err != nil {
		return err
	}
	fail := func(msg string) error {
		msg = strings.TrimSpace(msg)
		if len(msg) > 1000 {
			msg = msg[:1000]
		}
		_, _ = m.db.Exec(ctx, `UPDATE games SET runtime_error = $2, runtime_error_at = now(), updated_at = now() WHERE id = $1`, s.a.gameID, msg)
		m.logger.Error("game runtime restore failed", "game_id", s.a.gameID, "type_id", gr.TypeID, "error", msg)
		return errors.New(msg)
	}

	tp, ok := m.types.Get(gr.TypeID)
	if !ok {
		s.a.closeEngine()
		s.a.manifest = nil
		return fail(fmt.Sprintf("Тип игры %q не установлен в сборке", gr.TypeID))
	}
	entry, modules, err := tp.LuaSources()
	if err != nil {
		s.a.closeEngine()
		s.a.manifest = nil
		return fail("Не удалось загрузить Lua-пакет: " + err.Error())
	}
	eng, err := luaengine.NewEngine(entry, modules, m.limits)
	if err != nil {
		s.a.closeEngine()
		s.a.manifest = nil
		return fail("Ошибка загрузки Lua-логики: " + err.Error())
	}
	s.a.closeEngine()
	s.a.engine = eng
	s.a.manifest = &tp.Manifest

	if _, err := m.db.Exec(ctx, `UPDATE games SET runtime_error = NULL, runtime_error_at = NULL WHERE id = $1`, s.a.gameID); err != nil {
		return err
	}
	if err := m.SubmitSameActorRestore(ctx, s); err != nil {
		return err
	}
	return nil
}

// SubmitSameActorRestore is implemented below as a method wrapper that avoids
// re-entering the actor queue from within the actor goroutine.
func (m *Manager) SubmitSameActorRestore(ctx context.Context, s *Session) error {
	_, err := s.execute(ctx, ExecuteOptions{Callback: "on_restore", Optional: true, AllowFinished: true}, true)
	if err != nil {
		var biz *luaengine.BusinessError
		if errors.As(err, &biz) {
			s.setRuntimeError(ctx, biz.Message)
		} else {
			msg := err.Error()
			if len(msg) > 1000 {
				msg = msg[:1000]
			}
			s.setRuntimeError(ctx, msg)
		}
		s.a.closeEngine()
		return err
	}
	return nil
}

func (s *Session) setRuntimeError(ctx context.Context, msg string) {
	_, _ = s.m.db.Exec(ctx, `UPDATE games SET runtime_error = $2, runtime_error_at = now(), updated_at = now() WHERE id = $1`, s.a.gameID, msg)
}

func loadReadOnlyData(ctx context.Context, q Querier, gameID uuid.UUID) ([]luaengine.Team, []luaengine.Task, []luaengine.Group, []luaengine.Attempt, error) {
	var teams []luaengine.Team
	rows, err := q.Query(ctx, `SELECT id::text, number, active FROM teams WHERE game_id = $1 ORDER BY number`, gameID)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	for rows.Next() {
		var t luaengine.Team
		if err := rows.Scan(&t.ID, &t.Number, &t.Active); err != nil {
			rows.Close()
			return nil, nil, nil, nil, err
		}
		teams = append(teams, t)
	}
	rows.Close()
	if rows.Err() != nil {
		return nil, nil, nil, nil, rows.Err()
	}

	var tasks []luaengine.Task
	rows, err = q.Query(ctx, `SELECT id::text, title, group_id::text, position, max_score FROM tasks WHERE game_id = $1 AND deleted_at IS NULL ORDER BY position, created_at`, gameID)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	for rows.Next() {
		var t luaengine.Task
		if err := rows.Scan(&t.ID, &t.Title, &t.GroupID, &t.Position, &t.MaxScore); err != nil {
			rows.Close()
			return nil, nil, nil, nil, err
		}
		tasks = append(tasks, t)
	}
	rows.Close()
	if rows.Err() != nil {
		return nil, nil, nil, nil, rows.Err()
	}

	var groups []luaengine.Group
	rows, err = q.Query(ctx, `SELECT id::text, name, is_default FROM task_groups WHERE game_id = $1 ORDER BY is_default DESC, created_at`, gameID)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	for rows.Next() {
		var g luaengine.Group
		if err := rows.Scan(&g.ID, &g.Name, &g.IsDefault); err != nil {
			rows.Close()
			return nil, nil, nil, nil, err
		}
		groups = append(groups, g)
	}
	rows.Close()
	if rows.Err() != nil {
		return nil, nil, nil, nil, rows.Err()
	}

	// Only non-cancelled attempts are exposed to Lua. Ordering by seq gives a
	// stable "last attempt wins" definition without duplicating results in state.
	var attempts []luaengine.Attempt
	rows, err = q.Query(ctx, `
		SELECT seq, id::text, team_id::text, task_id::text, score, outcome, created_at
		FROM attempts
		WHERE game_id = $1 AND cancelled_at IS NULL
		ORDER BY seq`, gameID)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	for rows.Next() {
		var a luaengine.Attempt
		var createdAt time.Time
		if err := rows.Scan(&a.Seq, &a.ID, &a.TeamID, &a.TaskID, &a.Score, &a.Outcome, &createdAt); err != nil {
			rows.Close()
			return nil, nil, nil, nil, err
		}
		a.CreatedAtMs = createdAt.UnixMilli()
		attempts = append(attempts, a)
	}
	rows.Close()
	if rows.Err() != nil {
		return nil, nil, nil, nil, rows.Err()
	}
	return teams, tasks, groups, attempts, nil
}

func logLuaLogs(logger *slog.Logger, lr *luaengine.Result, gameID uuid.UUID, typeID, callback string, actorID *uuid.UUID) {
	if lr == nil {
		return
	}
	for _, entry := range lr.Logs {
		attrs := []any{"game_id", gameID.String(), "type_id", typeID, "callback", callback, "msg", entry.Message}
		if actorID != nil {
			attrs = append(attrs, "actor_user_id", actorID.String())
		}
		switch entry.Level {
		case "error":
			logger.Error("lua log", attrs...)
		case "warn":
			logger.Warn("lua log", attrs...)
		case "debug":
			logger.Debug("lua log", attrs...)
		default:
			logger.Info("lua log", attrs...)
		}
	}
}

// enqueueTimer is called from a scheduler goroutine. It never calls Lua directly.
func (m *Manager) enqueueTimer(gameID uuid.UUID, timerID string, instance uint64, data []byte) {
	a, err := m.getActor(gameID)
	if err != nil {
		return
	}
	j := &job{
		ctx: context.Background(),
		fn: func(ctx context.Context, s *Session) error {
			if !m.timers.IsCurrent(gameID, timerID, instance) {
				return nil
			}
			var dataVal any
			if err := json.Unmarshal(data, &dataVal); err != nil {
				dataVal = map[string]any{}
			}
			if s.a.engine != nil && s.a.engine.HasCallback("on_timer") {
				_, err := s.Execute(ctx, ExecuteOptions{
					Callback:      "on_timer",
					Args:          []any{timerID, dataVal},
					AllowFinished: true,
				})
				if err != nil {
					m.logger.Error("on_timer failed", "game_id", gameID, "timer_id", timerID, "error", err.Error())
				}
			}
			m.timers.CompleteFired(gameID, timerID, instance)
			return nil
		},
	}
	select {
	case a.jobs <- j:
	case <-a.stop:
	}
}
