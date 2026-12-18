package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"mathgames/backend/internal/auth"
	"mathgames/backend/internal/luaengine"
	"mathgames/backend/internal/runtime"
)

type CreateGameInput struct {
	Name      string          `json:"name"`
	TypeID    string          `json:"type_id"`
	TeamCount int             `json:"team_count"`
	Settings  json.RawMessage `json:"settings"`
}

type CreateGameResult struct {
	Game         *GameDTO `json:"game"`
	ClassURL     string   `json:"class_url"`
	PresenterURL string   `json:"presenter_url"`
	Revision     int64    `json:"revision"`
}

type GameListItem struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	TypeID      string     `json:"type_id"`
	TypeName    string     `json:"type_name"`
	Finished    bool       `json:"finished"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	TeamCount   int        `json:"team_count"`
	ScoringMode string     `json:"scoring_mode"`
}

func (s *Service) ListGames(ctx context.Context, finished bool) ([]GameListItem, error) {
	rows, err := s.DB.Query(ctx, `
		SELECT g.id, g.name, g.type_id, g.finished, g.finished_at, g.created_at, gt.scoring_mode,
		       (SELECT count(*) FROM teams t WHERE t.game_id = g.id AND t.active)
		FROM games g JOIN game_types gt ON gt.type_id = g.type_id
		WHERE g.finished = $1
		ORDER BY g.created_at DESC
		LIMIT 200`, finished)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GameListItem{}
	for rows.Next() {
		var it GameListItem
		var id uuid.UUID
		if err := rows.Scan(&id, &it.Name, &it.TypeID, &it.Finished, &it.FinishedAt, &it.CreatedAt, &it.ScoringMode, &it.TeamCount); err != nil {
			return nil, err
		}
		it.ID = id.String()
		it.TypeName = it.TypeID
		if tp, ok := s.Types.Get(it.TypeID); ok {
			it.TypeName = tp.Manifest.Name
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// CreateGame runs Lua on_create and atomically persists the new game, its creator
// presenter, teams 1..N, default task group, events and outbox rows.
func (s *Service) CreateGame(ctx context.Context, user *auth.User, in CreateGameInput) (*CreateGameResult, error) {
	name, err := validateName("name", in.Name, 1, 200)
	if err != nil {
		return nil, err
	}
	if in.TeamCount < 1 || in.TeamCount > 100 {
		return nil, BadRequest("invalid_team_count", "Количество команд должно быть от 1 до 100")
	}
	if !idReTypeID.MatchString(in.TypeID) {
		return nil, BadRequest("invalid_type_id", "Некорректный идентификатор типа игры")
	}
	tp, ok := s.Types.Get(in.TypeID)
	if !ok {
		return nil, BadRequest("unknown_game_type", "Тип игры не установлен")
	}
	var scoringMode string
	var active bool
	err = s.DB.QueryRow(ctx, `SELECT scoring_mode, active FROM game_types WHERE type_id = $1`, in.TypeID).Scan(&scoringMode, &active)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, BadRequest("type_not_registered", "Тип игры не зарегистрирован администратором")
	}
	if err != nil {
		return nil, err
	}
	if !active {
		return nil, BadRequest("type_inactive", "Тип игры деактивирован")
	}
	settingsBytes, settingsVal, err := validateJSONObject(in.Settings, s.Limits.MaxStateBytes)
	if err != nil {
		return nil, err
	}

	entry, modules, err := tp.LuaSources()
	if err != nil {
		s.Logger.Error("load lua package failed", "type_id", in.TypeID, "error", err.Error())
		return nil, newErr(500, "lua_load_error", "Не удалось загрузить игровую логику")
	}
	eng, err := luaengine.NewEngine(entry, modules, s.Limits)
	if err != nil {
		s.Logger.Error("init lua engine failed", "type_id", in.TypeID, "error", err.Error())
		return nil, newErr(500, "lua_load_error", "Не удалось инициализировать игровую логику")
	}
	engineOwned := true
	defer func() {
		if engineOwned {
			eng.Close()
		}
	}()

	now := s.Now()
	gameID := uuid.New()
	teamRows := make([]luaengine.Team, 0, in.TeamCount)
	teamIDs := make([]uuid.UUID, 0, in.TeamCount)
	for i := 1; i <= in.TeamCount; i++ {
		id := uuid.New()
		teamIDs = append(teamIDs, id)
		teamRows = append(teamRows, luaengine.Team{ID: id.String(), Number: i, Active: true})
	}
	defaultGroupID := uuid.New()
	groups := []luaengine.Group{{ID: defaultGroupID.String(), Name: DefaultGroupName, IsDefault: true}}

	lr, err := eng.Call(ctx, "on_create", luaengine.Input{
		BaseRevision: 0, State: []byte("{}"), Settings: settingsBytes, Teams: teamRows, Groups: groups, Now: now,
	}, []any{settingsVal}, luaengine.CallOptions{AllowSettingsSet: true, AllowTaskCreate: true})
	if err != nil {
		var biz *luaengine.BusinessError
		if !errors.As(err, &biz) {
			s.Logger.Error("on_create failed", "type_id", in.TypeID, "game_id", gameID, "error", err.Error())
		}
		return nil, mapError(err)
	}
	for _, l := range lr.Logs {
		s.Logger.Info("lua log", "game_id", gameID.String(), "type_id", in.TypeID, "callback", "on_create", "level", l.Level, "msg", l.Message)
	}
	if len(lr.Timers) > s.Limits.MaxTimers {
		return nil, newErr(500, "lua_error", "Игровая логика запросила слишком много таймеров")
	}
	if len(lr.Events) > s.Limits.MaxEvents {
		return nil, newErr(500, "lua_error", "Игровая логика создала слишком много событий")
	}
	if len(lr.TaskCreates) > 500 {
		return nil, newErr(500, "lua_error", "Игровая логика создала слишком много задач")
	}

	effectiveSettings := settingsBytes
	if lr.SettingsChanged {
		effectiveSettings = lr.Settings
	}
	rev := int64(0)
	if lr.StateChanged || lr.SettingsChanged || lr.FinishedChanged {
		rev = 1
	}

	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	finishedAt := (*time.Time)(nil)
	if lr.Finished {
		finishedAt = &now
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO games (id, name, type_id, logic_version, created_by, finished, finished_at, settings, plugin_state, state_revision, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb, $9::jsonb, $10, $11, $11)`,
		gameID, name, in.TypeID, tp.Manifest.Version, user.ID, lr.Finished, finishedAt, string(effectiveSettings), string(lr.State), rev, now); err != nil {
		return nil, fmt.Errorf("insert game: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO game_presenters (game_id, user_id, role) VALUES ($1, $2, 'creator')`, gameID, user.ID); err != nil {
		return nil, err
	}
	for i, id := range teamIDs {
		if _, err := tx.Exec(ctx, `INSERT INTO teams (id, game_id, number, active) VALUES ($1, $2, $3, true)`, id, gameID, i+1); err != nil {
			return nil, err
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO task_groups (id, game_id, name, is_default) VALUES ($1, $2, $3, true)`, defaultGroupID, gameID, DefaultGroupName); err != nil {
		return nil, err
	}
	for _, tc := range lr.TaskCreates {
		groupID, err := uuid.Parse(tc.GroupID)
		if err != nil || groupID != defaultGroupID {
			return nil, newErr(500, "lua_error", "Игровая логика запросила задачу в неизвестной группе")
		}
		title := strings.TrimSpace(tc.Title)
		if title == "" || tc.Position < 0 || tc.MaxScore < 0 {
			return nil, newErr(500, "lua_error", "Игровая логика передала некорректные параметры задачи")
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO tasks (id, game_id, group_id, title, position, max_score, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $7)`,
			uuid.New(), gameID, groupID, title, tc.Position, tc.MaxScore, now); err != nil {
			return nil, fmt.Errorf("insert provisioned task: %w", err)
		}
	}

	w, err := runtime.NewTxWriter(ctx, tx, gameID, rev, now)
	if err != nil {
		return nil, err
	}
	if _, err := w.AddEvent(ctx, "core", "game.created", "presenters", marshalJSON(map[string]any{
		"game_id": gameID, "name": name, "type_id": in.TypeID, "team_count": in.TeamCount,
	}), &user.ID); err != nil {
		return nil, err
	}
	for _, ev := range lr.Events {
		if _, err := w.AddEvent(ctx, "lua", ev.Type, ev.Audience, ev.Data, &user.ID); err != nil {
			return nil, err
		}
	}
	if lr.FinishedChanged {
		if _, err := w.AddEvent(ctx, "core", "game.finished", "public", []byte(`{"finished":true}`), &user.ID); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit create game: %w", err)
	}

	if err := s.Runtime.RegisterActor(gameID, eng, &tp.Manifest); err != nil {
		return nil, err
	}
	engineOwned = false
	s.Runtime.ApplyTimers(gameID, lr.Timers)
	if w.HasOutbox {
		s.NotifyOutbox()
	}

	gr, err := runtime.LoadGameRow(ctx, s.DB, gameID)
	if err != nil {
		return nil, err
	}
	dto := gameDTOFromRow(gr, scoringMode, s, tp.Manifest)
	dto.TeamCount = in.TeamCount
	return &CreateGameResult{
		Game:         dto,
		ClassURL:     "/game/" + gameID.String() + "/class",
		PresenterURL: "/game/" + gameID.String() + "/host",
		Revision:     gr.Revision,
	}, nil
}

const DefaultGroupName = "По умолчанию"

var idReTypeID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,62}$`)

func gameDTOFromRow(gr *runtime.GameRow, scoringMode string, s *Service, m any) *GameDTO {
	dto := &GameDTO{
		ID: gr.ID.String(), Name: gr.Name, TypeID: gr.TypeID, LogicVersion: gr.LogicVersion,
		ScoringMode: scoringMode, Finished: gr.Finished, FinishedAt: gr.FinishedAt, CreatedAt: gr.CreatedAt,
	}
	s.fillTypeInfo(dto)
	return dto
}

// ClassView is the anonymous public view of a game. It never contains materials.
type ClassView struct {
	Game        *GameDTO  `json:"game"`
	Revision    int64     `json:"revision"`
	LuaView     any       `json:"lua_view"`
	Unavailable bool      `json:"unavailable"`
	ServerTime  time.Time `json:"server_time"`
}

func (s *Service) GetClassView(ctx context.Context, gameID uuid.UUID) (*ClassView, error) {
	gr, dto, err := s.loadGameDTO(ctx, s.DB, gameID)
	if err != nil {
		return nil, err
	}
	out := &ClassView{Game: dto, Revision: gr.Revision, ServerTime: s.Now()}
	if gr.RuntimeError != nil && !gr.Finished {
		out.Unavailable = true
		return out, nil
	}
	res, err := s.Runtime.View(ctx, gameID, "get_class_view", false)
	if err != nil {
		var unavailable *runtime.RuntimeUnavailableError
		if errors.As(err, &unavailable) {
			out.Unavailable = true
			return out, nil
		}
		var luaErr *luaengine.TechnicalError
		if errors.As(err, &luaErr) {
			s.Logger.Error("get_class_view failed", "game_id", gameID, "error", luaErr.Error())
			return nil, mapError(err)
		}
		return nil, mapError(err)
	}
	out.LuaView = res.Value
	out.Revision = res.Revision
	return out, nil
}

type CurrentUserInfo struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	IsCreator   bool   `json:"is_creator"`
}

type PresenterView struct {
	Game         *GameDTO        `json:"game"`
	Revision     int64           `json:"revision"`
	LuaView      any             `json:"lua_view"`
	RuntimeError *string         `json:"runtime_error"`
	CurrentUser  CurrentUserInfo `json:"current_user"`
	ServerTime   time.Time       `json:"server_time"`
}

func (s *Service) GetPresenterView(ctx context.Context, gameID, userID uuid.UUID, user *auth.User) (*PresenterView, error) {
	role, err := s.presenterRole(ctx, s.DB, gameID, userID)
	if err != nil {
		return nil, err
	}
	gr, dto, err := s.loadGameDTO(ctx, s.DB, gameID)
	if err != nil {
		return nil, err
	}
	out := &PresenterView{
		Game: dto, Revision: gr.Revision, RuntimeError: gr.RuntimeError, ServerTime: s.Now(),
		CurrentUser: CurrentUserInfo{ID: userID.String(), Username: user.Username, DisplayName: user.Display(), IsCreator: role == "creator"},
	}
	res, err := s.Runtime.View(ctx, gameID, "get_presenter_view", true)
	if err != nil {
		var unavailable *runtime.RuntimeUnavailableError
		if errors.As(err, &unavailable) {
			msg := unavailable.Message
			if out.RuntimeError == nil {
				out.RuntimeError = &msg
			}
			return out, nil
		}
		var luaErr *luaengine.TechnicalError
		if errors.As(err, &luaErr) {
			s.Logger.Error("get_presenter_view failed", "game_id", gameID, "error", luaErr.Error())
			return nil, mapError(err)
		}
		return nil, mapError(err)
	}
	out.LuaView = res.Value
	out.Revision = res.Revision
	return out, nil
}

// FinishGame marks the game finished, calling on_core_event(game.finished) first.
func (s *Service) FinishGame(ctx context.Context, gameID, userID uuid.UUID) (int64, error) {
	if _, err := s.presenterRole(ctx, s.DB, gameID, userID); err != nil {
		return 0, err
	}
	var rev int64
	err := s.Runtime.Submit(ctx, gameID, func(ctx context.Context, sess *runtime.Session) error {
		gr, err := runtime.LoadGameRow(ctx, s.DB, gameID)
		if err != nil {
			return err
		}
		if gr.Finished {
			rev = gr.Revision
			return nil
		}
		res, err := sess.Execute(ctx, runtime.ExecuteOptions{
			Callback: "on_core_event",
			Args: []any{map[string]any{
				"type": "game.finished",
				"data": map[string]any{},
			}},
			Optional: true,
			Finish:   true,
			ActorID:  &userID,
		})
		if err != nil {
			return err
		}
		rev = res.Revision
		return nil
	})
	if err != nil {
		return 0, mapError(err)
	}
	return rev, nil
}

// DeleteGame permanently removes a finished game: it stops the runtime and
// timers, deletes the game and all related rows, then removes stored files.
func (s *Service) DeleteGame(ctx context.Context, admin *auth.User, gameID uuid.UUID) error {
	if admin == nil || !admin.IsAdmin(s.Cfg.AdminGroup) {
		return Forbidden("admin_required", "Требуются права администратора")
	}
	var finished bool
	err := s.DB.QueryRow(ctx, `SELECT finished FROM games WHERE id = $1`, gameID).Scan(&finished)
	if errors.Is(err, pgx.ErrNoRows) {
		return NotFound("game_not_found", "Игра не найдена")
	}
	if err != nil {
		return err
	}
	if !finished {
		return Conflict("game_not_finished", "Удалить можно только завершённую игру")
	}
	if s.Runtime != nil {
		if err := s.Runtime.RemoveGame(ctx, gameID); err != nil {
			return err
		}
	}
	if s.Hub != nil {
		s.Hub.CloseGame(gameID)
	}
	tag, err := s.DB.Exec(ctx, `DELETE FROM games WHERE id = $1`, gameID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return NotFound("game_not_found", "Игра не найдена")
	}
	if s.Files != nil {
		if err := s.Files.RemoveGame(gameID); err != nil {
			s.Logger.Error("remove game files failed", "game_id", gameID, "error", err.Error())
		}
	}
	return nil
}

// UpdateSettings asks Lua on_settings_change to accept proposed settings.
func (s *Service) UpdateSettings(ctx context.Context, gameID, userID uuid.UUID, raw json.RawMessage) (json.RawMessage, int64, error) {
	if _, err := s.presenterRole(ctx, s.DB, gameID, userID); err != nil {
		return nil, 0, err
	}
	_, proposed, err := validateJSONObject(raw, s.Limits.MaxStateBytes)
	if err != nil {
		return nil, 0, err
	}
	var settingsOut json.RawMessage
	var rev int64
	err = s.Runtime.Submit(ctx, gameID, func(ctx context.Context, sess *runtime.Session) error {
		if !sess.HasCallback("on_settings_change") {
			return Unprocessable("settings_not_allowed", "Тип игры не поддерживает изменение настроек")
		}
		res, err := sess.Execute(ctx, runtime.ExecuteOptions{
			Callback:         "on_settings_change",
			Args:             []any{proposed},
			AllowSettingsSet: true,
			ActorID:          &userID,
			Commit: func(ctx context.Context, tx pgx.Tx, w *runtime.TxWriter, cur *runtime.GameRow, lr *luaengine.Result) error {
				if !lr.SettingsSet {
					return Unprocessable("settings_rejected", "Игровая логика не приняла новые настройки")
				}
				// Log accepted settings change (presenters-only event).
				_, err := w.AddEvent(ctx, "core", "settings.changed", "presenters",
					marshalJSON(map[string]any{"settings": json.RawMessage(lr.Settings)}), &userID)
				return err
			},
		})
		if err != nil {
			return err
		}
		settingsOut = append(json.RawMessage(nil), res.Game.Settings...)
		rev = res.Revision
		return nil
	})
	if err != nil {
		return nil, 0, mapError(err)
	}
	return settingsOut, rev, nil
}

// ---- Manual state editing ----

type StateAuditDTO struct {
	ID        int64           `json:"id"`
	Author    *UserRef        `json:"author"`
	Reason    string          `json:"reason"`
	OldState  json.RawMessage `json:"old_state"`
	NewState  json.RawMessage `json:"new_state"`
	CreatedAt time.Time       `json:"created_at"`
}

type StateView struct {
	State        json.RawMessage `json:"state"`
	Revision     int64           `json:"revision"`
	RuntimeError *string         `json:"runtime_error"`
	Audit        []StateAuditDTO `json:"audit"`
}

func (s *Service) GetState(ctx context.Context, gameID, userID uuid.UUID) (*StateView, error) {
	if _, err := s.presenterRole(ctx, s.DB, gameID, userID); err != nil {
		return nil, err
	}
	gr, err := runtime.LoadGameRow(ctx, s.DB, gameID)
	if err != nil {
		return nil, mapError(err)
	}
	out := &StateView{State: json.RawMessage(gr.PluginState), Revision: gr.Revision, RuntimeError: gr.RuntimeError, Audit: []StateAuditDTO{}}
	rows, err := s.DB.Query(ctx, `
		SELECT a.id, a.author_user_id, u.username, u.display_name, a.reason, a.old_state, a.new_state, a.created_at
		FROM game_state_audit a JOIN users u ON u.id = a.author_user_id
		WHERE a.game_id = $1 ORDER BY a.id DESC LIMIT 50`, gameID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var a StateAuditDTO
		var authorID uuid.UUID
		var username, displayName string
		var oldState []byte
		if err := rows.Scan(&a.ID, &authorID, &username, &displayName, &a.Reason, &oldState, &a.NewState, &a.CreatedAt); err != nil {
			return nil, err
		}
		a.OldState = json.RawMessage(oldState)
		a.Author = &UserRef{ID: authorID.String(), Username: username, DisplayName: displayName}
		out.Audit = append(out.Audit, a)
	}
	return out, rows.Err()
}

type EditStateResult struct {
	State    json.RawMessage `json:"state"`
	Revision int64           `json:"revision"`
}

// EditState manually replaces plugin_state, recording old/new state in game_state_audit.
func (s *Service) EditState(ctx context.Context, gameID, userID uuid.UUID, rawState json.RawMessage, reason string) (*EditStateResult, error) {
	if _, err := s.presenterRole(ctx, s.DB, gameID, userID); err != nil {
		return nil, err
	}
	if len(rawState) == 0 {
		return nil, BadRequest("invalid_state", "Необходимо передать state")
	}
	if len(rawState) > s.Limits.MaxStateBytes {
		return nil, BadRequest("state_too_large", "Состояние превышает допустимый размер")
	}
	var decoded any
	if err := json.Unmarshal(rawState, &decoded); err != nil {
		return nil, BadRequest("invalid_state", "state должен быть корректным JSON")
	}
	canonical, err := json.Marshal(decoded)
	if err != nil {
		return nil, BadRequest("invalid_state", "state должен быть корректным JSON")
	}
	reason = strings.TrimSpace(reason)
	if len([]rune(reason)) > 500 {
		return nil, BadRequest("invalid_reason", "Причина слишком длинная")
	}

	var out *EditStateResult
	err = s.Runtime.Submit(ctx, gameID, func(ctx context.Context, sess *runtime.Session) error {
		now := s.Now()
		tx, err := s.DB.Begin(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback(ctx) }()
		var oldState []byte
		var curRev int64
		var finished bool
		if err := tx.QueryRow(ctx, `SELECT plugin_state, state_revision, finished FROM games WHERE id = $1 FOR UPDATE`, gameID).
			Scan(&oldState, &curRev, &finished); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return NotFound("game_not_found", "Игра не найдена")
			}
			return err
		}
		if finished {
			return ErrGameFinishedWrapped()
		}
		newRev := curRev + 1
		cmd, err := tx.Exec(ctx, `UPDATE games SET plugin_state = $2::jsonb, state_revision = $3, updated_at = now() WHERE id = $1 AND state_revision = $4`,
			gameID, string(canonical), newRev, curRev)
		if err != nil {
			return err
		}
		if cmd.RowsAffected() != 1 {
			return runtime.ErrRevisionConflict
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO game_state_audit (game_id, author_user_id, old_state, new_state, reason, created_at)
			VALUES ($1, $2, $3::jsonb, $4::jsonb, $5, $6)`,
			gameID, userID, string(oldState), string(canonical), reason, now); err != nil {
			return err
		}
		w, err := runtime.NewTxWriter(ctx, tx, gameID, newRev, now)
		if err != nil {
			return err
		}
		if _, err := w.AddEvent(ctx, "audit", "state.edited", "presenters", marshalJSON(map[string]any{
			"revision": newRev, "reason": reason, "author_id": userID,
		}), &userID); err != nil {
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
		if w.HasOutbox {
			s.NotifyOutbox()
		}
		out = &EditStateResult{State: canonical, Revision: newRev}
		return nil
	})
	if err != nil {
		return nil, mapError(err)
	}
	return out, nil
}

func ErrGameFinishedWrapped() error { return runtime.ErrGameFinished }

// RetryRuntime recreates the Lua state and calls on_restore.
func (s *Service) RetryRuntime(ctx context.Context, gameID, userID uuid.UUID) (bool, *string, error) {
	if _, err := s.presenterRole(ctx, s.DB, gameID, userID); err != nil {
		return false, nil, err
	}
	retryErr := s.Runtime.RetryRuntime(ctx, gameID)
	gr, err := runtime.LoadGameRow(ctx, s.DB, gameID)
	if err != nil {
		return false, nil, mapError(err)
	}
	if retryErr != nil {
		msg := retryErr.Error()
		return false, &msg, nil
	}
	return true, gr.RuntimeError, nil
}

var _ = sql.ErrNoRows

type SettingsView struct {
	Settings json.RawMessage `json:"settings"`
	Revision int64           `json:"revision"`
}

// GetSettings returns stored settings for presenters (used by the settings editor).
func (s *Service) GetSettings(ctx context.Context, gameID, userID uuid.UUID) (*SettingsView, error) {
	if _, err := s.presenterRole(ctx, s.DB, gameID, userID); err != nil {
		return nil, err
	}
	gr, err := runtime.LoadGameRow(ctx, s.DB, gameID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, NotFound("game_not_found", "Игра не найдена")
		}
		return nil, err
	}
	return &SettingsView{Settings: json.RawMessage(gr.Settings), Revision: gr.Revision}, nil
}
