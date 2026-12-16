package service

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"mathgames/backend/internal/config"
	"mathgames/backend/internal/gametypes"
	"mathgames/backend/internal/luaengine"
	"mathgames/backend/internal/realtime"
	"mathgames/backend/internal/runtime"
	"mathgames/backend/internal/storage"
)

// Service implements application use cases over the database and game runtime.
type Service struct {
	DB      *pgxpool.Pool
	Cfg     *config.Config
	Types   *gametypes.Registry
	Hub     *realtime.Hub
	Files   *storage.Store
	Logger  *slog.Logger
	Runtime *runtime.Manager
	Limits  luaengine.Limits

	outboxSignal chan struct{}
	Now          func() time.Time
}

func New(db *pgxpool.Pool, cfg *config.Config, types *gametypes.Registry, files *storage.Store, logger *slog.Logger) *Service {
	return &Service{
		DB:           db,
		Cfg:          cfg,
		Types:        types,
		Hub:          realtime.NewHub(logger),
		Files:        files,
		Logger:       logger,
		Limits:       LuaLimits(cfg),
		outboxSignal: make(chan struct{}, 1),
		Now:          func() time.Time { return time.Now().UTC() },
	}
}

func LuaLimits(cfg *config.Config) luaengine.Limits {
	return luaengine.Limits{
		Timeout:        cfg.LuaTimeout,
		MaxStateBytes:  cfg.LuaMaxStateBytes,
		MaxEventBytes:  cfg.LuaMaxEventBytes,
		MaxEvents:      cfg.LuaMaxEvents,
		MaxTimers:      cfg.LuaMaxTimers,
		MaxTimerDelay:  cfg.LuaMaxTimerDelay,
		MaxActionBytes: cfg.LuaMaxActionBytes,
	}
}

// InitRuntime wires the game runtime with this service (outbox notifications).
func (s *Service) InitRuntime() {
	s.Runtime = runtime.NewManager(s.DB, s.Types, s.Limits, s.Logger, s.NotifyOutbox)
}

// NotifyOutbox wakes the outbox dispatcher without blocking.
func (s *Service) NotifyOutbox() {
	select {
	case s.outboxSignal <- struct{}{}:
	default:
	}
}

// RunOutbox publishes pending outbox events until ctx is cancelled.
func (s *Service) RunOutbox(ctx context.Context) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.outboxSignal:
		case <-ticker.C:
		}
		if err := s.FlushOutbox(ctx); err != nil && !errors.Is(err, context.Canceled) {
			s.Logger.Error("outbox flush failed", "error", err.Error())
		}
	}
}

type wsEventDTO struct {
	ID          int64           `json:"id"`
	GameID      string          `json:"game_id"`
	Seq         int64           `json:"seq"`
	Revision    int64           `json:"revision"`
	Kind        string          `json:"kind"`
	EventType   string          `json:"event_type"`
	Audience    string          `json:"audience"`
	Data        json.RawMessage `json:"data"`
	ActorUserID *string         `json:"actor_user_id,omitempty"`
	CreatedAt   time.Time       `json:"created_at"`
}

type wsEventMessage struct {
	Type  string     `json:"type"`
	Event wsEventDTO `json:"event"`
}

// FlushOutbox publishes pending non-internal events to WebSocket subscribers.
func (s *Service) FlushOutbox(ctx context.Context) error {
	for {
		rows, err := s.DB.Query(ctx, `
			SELECT o.id, e.id, e.game_id, e.seq, e.revision, e.kind, e.type, e.audience, e.data, e.actor_user_id, e.created_at
			FROM event_outbox o JOIN game_events e ON e.id = o.event_id
			WHERE o.published_at IS NULL
			ORDER BY o.id
			LIMIT 200`)
		if err != nil {
			return err
		}
		type pending struct {
			outboxID int64
			gameID   uuid.UUID
			audience string
			msg      []byte
		}
		var items []pending
		var outboxIDs []int64
		for rows.Next() {
			var outboxID, id, seq, rev int64
			var gameID uuid.UUID
			var kind, eventType, audience string
			var data []byte
			var actor *uuid.UUID
			var createdAt time.Time
			if err := rows.Scan(&outboxID, &id, &gameID, &seq, &rev, &kind, &eventType, &audience, &data, &actor, &createdAt); err != nil {
				rows.Close()
				return err
			}
			dto := wsEventDTO{
				ID: id, GameID: gameID.String(), Seq: seq, Revision: rev, Kind: kind,
				EventType: eventType, Audience: audience, Data: json.RawMessage(data), CreatedAt: createdAt,
			}
			if actor != nil {
				a := actor.String()
				dto.ActorUserID = &a
			}
			msg, err := json.Marshal(wsEventMessage{Type: "event", Event: dto})
			if err != nil {
				rows.Close()
				return err
			}
			items = append(items, pending{outboxID: outboxID, gameID: gameID, audience: audience, msg: msg})
			outboxIDs = append(outboxIDs, outboxID)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		if len(items) == 0 {
			return nil
		}
		for _, it := range items {
			if it.audience == "internal" {
				continue
			}
			s.Hub.PublishRaw(it.gameID, it.audience, it.msg)
		}
		if _, err := s.DB.Exec(ctx, `UPDATE event_outbox SET published_at = now() WHERE id = ANY($1)`, outboxIDs); err != nil {
			return err
		}
		if len(items) < 200 {
			return nil
		}
	}
}

// ---- shared helpers ----

type UserRef struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
}

func userRefFromPtr(id *uuid.UUID, username, displayName *string) *UserRef {
	if id == nil {
		return nil
	}
	u, d := "", ""
	if username != nil {
		u = *username
	}
	if displayName != nil {
		d = *displayName
	}
	if d == "" {
		d = u
	}
	return &UserRef{ID: id.String(), Username: u, DisplayName: d}
}

// GameDTO is the public/presenter metadata of a game (never includes plugin_state or materials).
type GameDTO struct {
	ID               string     `json:"id"`
	Name             string     `json:"name"`
	TypeID           string     `json:"type_id"`
	TypeName         string     `json:"type_name"`
	LogicVersion     string     `json:"logic_version"`
	ScoringMode      string     `json:"scoring_mode"`
	QuickScores      []float64  `json:"quick_scores"`
	AllowFailed      bool       `json:"allow_failed"`
	DefaultTeamCount int        `json:"default_team_count"`
	Finished         bool       `json:"finished"`
	FinishedAt       *time.Time `json:"finished_at,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	TeamCount        int        `json:"team_count"`
}

func (s *Service) fillTypeInfo(dto *GameDTO) {
	if tp, ok := s.Types.Get(dto.TypeID); ok {
		dto.TypeName = tp.Manifest.Name
		so := tp.Manifest.ScoringOptions()
		dto.QuickScores = so.QuickScores
		dto.AllowFailed = so.AllowFailed
		dto.DefaultTeamCount = so.DefaultTeamCount
	} else {
		if dto.TypeName == "" {
			dto.TypeName = dto.TypeID
		}
		if dto.QuickScores == nil {
			dto.QuickScores = []float64{}
		}
		dto.AllowFailed = true
		if dto.DefaultTeamCount == 0 {
			dto.DefaultTeamCount = 4
		}
	}
}

// loadGameDTO loads the games row and its metadata DTO.
func (s *Service) loadGameDTO(ctx context.Context, q runtime.Querier, gameID uuid.UUID) (*runtime.GameRow, *GameDTO, error) {
	gr, err := runtime.LoadGameRow(ctx, q, gameID)
	if err != nil {
		if errors.Is(err, pgxErrNoRows) {
			return nil, nil, NotFound("game_not_found", "Игра не найдена")
		}
		return nil, nil, err
	}
	var scoring string
	if err := q.QueryRow(ctx, `SELECT scoring_mode FROM game_types WHERE type_id = $1`, gr.TypeID).Scan(&scoring); err != nil && !errors.Is(err, pgxErrNoRows) {
		return nil, nil, err
	}
	var teamCount int
	if err := q.QueryRow(ctx, `SELECT count(*) FROM teams WHERE game_id = $1 AND active`, gameID).Scan(&teamCount); err != nil {
		return nil, nil, err
	}
	dto := &GameDTO{
		ID: gr.ID.String(), Name: gr.Name, TypeID: gr.TypeID, LogicVersion: gr.LogicVersion,
		ScoringMode: scoring, Finished: gr.Finished, FinishedAt: gr.FinishedAt, CreatedAt: gr.CreatedAt, TeamCount: teamCount,
	}
	s.fillTypeInfo(dto)
	return gr, dto, nil
}

// presenterRole verifies that userID is a presenter of the game and returns the role.
func (s *Service) presenterRole(ctx context.Context, q runtime.Querier, gameID, userID uuid.UUID) (string, error) {
	var role string
	err := q.QueryRow(ctx, `SELECT role FROM game_presenters WHERE game_id = $1 AND user_id = $2`, gameID, userID).Scan(&role)
	if err == nil {
		return role, nil
	}
	if !errors.Is(err, pgxErrNoRows) {
		return "", err
	}
	var exists bool
	if err := q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM games WHERE id = $1)`, gameID).Scan(&exists); err != nil {
		return "", err
	}
	if !exists {
		return "", NotFound("game_not_found", "Игра не найдена")
	}
	return "", Forbidden("not_presenter", "Вы не являетесь ведущим этой игры")
}

// RequirePresenter is used by HTTP handlers / WS upgrade to check access.
func (s *Service) RequirePresenter(ctx context.Context, gameID, userID uuid.UUID) (bool, error) {
	role, err := s.presenterRole(ctx, s.DB, gameID, userID)
	if err != nil {
		return false, err
	}
	return role == "creator", nil
}

// ensureEditable verifies the game exists and is not finished.
func (s *Service) ensureEditable(ctx context.Context, q runtime.Querier, gameID uuid.UUID) error {
	var finished bool
	err := q.QueryRow(ctx, `SELECT finished FROM games WHERE id = $1`, gameID).Scan(&finished)
	if err != nil {
		if errors.Is(err, pgxErrNoRows) {
			return NotFound("game_not_found", "Игра не найдена")
		}
		return err
	}
	if finished {
		return Conflict("game_finished", "Игра завершена, изменения недоступны")
	}
	return nil
}

// validateName checks a trimmed human-readable name.
func validateName(field, value string, minLen, maxLen int) (string, error) {
	v := strings.TrimSpace(value)
	n := utf8.RuneCountInString(v)
	if n < minLen || n > maxLen {
		return "", BadRequest("invalid_"+field, "Некорректная длина поля: "+field)
	}
	return v, nil
}

func validateFinite(f float64) bool {
	return !math.IsNaN(f) && !math.IsInf(f, 0)
}

func parseUUIDParam(s string) (uuid.UUID, error) {
	id, err := uuid.Parse(strings.TrimSpace(s))
	if err != nil {
		return uuid.Nil, BadRequest("invalid_id", "Некорректный идентификатор")
	}
	return id, nil
}

// validateJSONObject returns canonical JSON bytes and the decoded value.
func validateJSONObject(raw json.RawMessage, maxBytes int) ([]byte, map[string]any, error) {
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	if len(raw) > maxBytes {
		return nil, nil, BadRequest("payload_too_large", "Слишком большой JSON")
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, nil, BadRequest("invalid_json", "Некорректный JSON")
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, nil, BadRequest("invalid_json", "Ожидается JSON-объект")
	}
	b, err := json.Marshal(obj)
	if err != nil {
		return nil, nil, BadRequest("invalid_json", "Некорректный JSON")
	}
	if len(b) > maxBytes {
		return nil, nil, BadRequest("payload_too_large", "Слишком большой JSON")
	}
	return b, obj, nil
}

func marshalJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return []byte("{}")
	}
	return b
}

func ptr[T any](v T) *T { return &v }
