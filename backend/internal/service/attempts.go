package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"mathgames/backend/internal/auth"
	"mathgames/backend/internal/luaengine"
	"mathgames/backend/internal/runtime"
)

type AttemptDTO struct {
	ID                   string          `json:"id"`
	GameID               string          `json:"game_id"`
	TeamID               string          `json:"team_id"`
	TeamNumber           int             `json:"team_number"`
	TaskID               string          `json:"task_id"`
	TaskTitle            string          `json:"task_title"`
	GroupID              string          `json:"group_id"`
	PresenterID          string          `json:"presenter_id"`
	PresenterUsername    string          `json:"presenter_username"`
	PresenterDisplayName string          `json:"presenter_display_name"`
	Score                float64         `json:"score"`
	Outcome              string          `json:"outcome"`
	Payload              json.RawMessage `json:"payload"`
	ActionID             string          `json:"action_id"`
	CreatedAt            time.Time       `json:"created_at"`
	CancelledAt          *time.Time      `json:"cancelled_at,omitempty"`
	CancelledBy          *UserRef        `json:"cancelled_by,omitempty"`
	CancelReason         string          `json:"cancel_reason,omitempty"`
	CancelActionID       string          `json:"-"`
}

const attemptSelect = `
SELECT a.id, a.game_id, a.team_id, t.number, a.task_id, tk.title, tk.group_id,
       a.presenter_id, pu.username, pu.display_name, a.score, a.outcome, a.payload, a.action_id, a.created_at,
       a.cancelled_at, a.cancelled_by, cu.username, cu.display_name, a.cancel_reason, COALESCE(a.cancel_action_id, '')
FROM attempts a
JOIN teams t ON t.id = a.team_id
JOIN tasks tk ON tk.id = a.task_id
JOIN users pu ON pu.id = a.presenter_id
LEFT JOIN users cu ON cu.id = a.cancelled_by
`

func scanAttempt(sc pgx.Row) (*AttemptDTO, error) {
	var a AttemptDTO
	var id, gameID, teamID, taskID, groupID, presenterID uuid.UUID
	var payload []byte
	var username, displayName string
	var cancelledAt *time.Time
	var cancelledBy *uuid.UUID
	var cancelUsername, cancelDisplayName *string
	var cancelReason string
	var cancelActionID string
	if err := sc.Scan(&id, &gameID, &teamID, &a.TeamNumber, &taskID, &a.TaskTitle, &groupID,
		&presenterID, &username, &displayName, &a.Score, &a.Outcome, &payload, &a.ActionID, &a.CreatedAt,
		&cancelledAt, &cancelledBy, &cancelUsername, &cancelDisplayName, &cancelReason, &cancelActionID); err != nil {
		return nil, err
	}
	a.ID = id.String()
	a.GameID = gameID.String()
	a.TeamID = teamID.String()
	a.TaskID = taskID.String()
	a.GroupID = groupID.String()
	a.PresenterID = presenterID.String()
	a.PresenterUsername = username
	a.PresenterDisplayName = displayName
	a.Payload = json.RawMessage(payload)
	a.CancelledAt = cancelledAt
	a.CancelReason = cancelReason
	a.CancelActionID = cancelActionID
	a.CancelledBy = userRefFromPtr(cancelledBy, cancelUsername, cancelDisplayName)
	return &a, nil
}

func (s *Service) loadAttemptDTO(ctx context.Context, q runtime.Querier, gameID, attemptID uuid.UUID) (*AttemptDTO, error) {
	row := q.QueryRow(ctx, attemptSelect+` WHERE a.game_id = $1 AND a.id = $2`, gameID, attemptID)
	a, err := scanAttempt(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, NotFound("attempt_not_found", "Попытка не найдена")
	}
	return a, err
}

type CreateAttemptInput struct {
	TeamID   string          `json:"team_id"`
	TaskID   string          `json:"task_id"`
	Score    float64         `json:"score"`
	Outcome  string          `json:"outcome"`
	Payload  json.RawMessage `json:"payload"`
	ActionID string          `json:"action_id"`
}

type AttemptResult struct {
	Attempt  *AttemptDTO `json:"attempt"`
	Revision int64       `json:"revision"`
	Created  bool        `json:"created"`
}

func normalizeActionID(given, fallback string) (string, error) {
	v := strings.TrimSpace(given)
	if v == "" {
		v = strings.TrimSpace(fallback)
	}
	if v == "" {
		return uuid.NewString(), nil
	}
	if len(v) > 128 {
		return "", BadRequest("invalid_action_id", "action_id слишком длинный")
	}
	for _, r := range v {
		if unicode.IsControl(r) {
			return "", BadRequest("invalid_action_id", "action_id содержит недопустимые символы")
		}
	}
	return v, nil
}

// CreateAttempt registers a new attempt through Lua on_attempt. The attempt is
// persisted only if the callback succeeds (or is absent).
func (s *Service) CreateAttempt(ctx context.Context, gameID uuid.UUID, user *auth.User, in CreateAttemptInput, idemKey string) (*AttemptResult, error) {
	if _, err := s.presenterRole(ctx, s.DB, gameID, user.ID); err != nil {
		return nil, err
	}
	teamID, err := parseUUIDParam(in.TeamID)
	if err != nil {
		return nil, BadRequest("invalid_team_id", "Некорректная команда")
	}
	taskID, err := parseUUIDParam(in.TaskID)
	if err != nil {
		return nil, BadRequest("invalid_task_id", "Некорректная задача")
	}
	if in.Outcome != "scored" && in.Outcome != "failed" {
		return nil, BadRequest("invalid_outcome", "outcome должен быть scored или failed")
	}
	if !validateFinite(in.Score) || in.Score > 1e9 || in.Score < -1e9 {
		return nil, BadRequest("invalid_score", "Балл должен быть конечным числом в допустимых пределах")
	}
	payloadBytes := in.Payload
	if len(payloadBytes) == 0 {
		payloadBytes = json.RawMessage(`{}`)
	}
	if len(payloadBytes) > s.Limits.MaxActionBytes {
		return nil, BadRequest("payload_too_large", "Слишком большой payload попытки")
	}
	var payloadVal any
	if err := json.Unmarshal(payloadBytes, &payloadVal); err != nil {
		return nil, BadRequest("invalid_payload", "payload должен быть корректным JSON")
	}
	payloadBytes, _ = json.Marshal(payloadVal)
	actionID, err := normalizeActionID(in.ActionID, idemKey)
	if err != nil {
		return nil, err
	}

	var result *AttemptResult
	err = s.Runtime.Submit(ctx, gameID, func(ctx context.Context, sess *runtime.Session) error {
		gr, err := runtime.LoadGameRow(ctx, s.DB, gameID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return NotFound("game_not_found", "Игра не найдена")
			}
			return err
		}
		if gr.Finished {
			return Conflict("game_finished", "Игра завершена, изменения недоступны")
		}
		if gr.RuntimeError != nil {
			return &runtime.RuntimeUnavailableError{Message: *gr.RuntimeError}
		}
		// Idempotent replay by action_id.
		existingRow := s.DB.QueryRow(ctx, attemptSelect+` WHERE a.game_id = $1 AND a.action_id = $2`, gameID, actionID)
		if existing, err := scanAttempt(existingRow); err == nil {
			result = &AttemptResult{Attempt: existing, Revision: gr.Revision, Created: false}
			return nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}

		var teamNumber int
		var teamActive bool
		err = s.DB.QueryRow(ctx, `SELECT number, active FROM teams WHERE id = $1 AND game_id = $2`, teamID, gameID).Scan(&teamNumber, &teamActive)
		if errors.Is(err, pgx.ErrNoRows) {
			return NotFound("team_not_found", "Команда не найдена")
		}
		if err != nil {
			return err
		}
		if !teamActive {
			return Unprocessable("team_inactive", "Команда неактивна")
		}
		var taskTitle, groupID, groupName string
		var deletedAt *time.Time
		err = s.DB.QueryRow(ctx, `
			SELECT t.title, t.group_id::text, g.name, t.deleted_at
			FROM tasks t JOIN task_groups g ON g.id = t.group_id
			WHERE t.id = $1 AND t.game_id = $2`, taskID, gameID).Scan(&taskTitle, &groupID, &groupName, &deletedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return NotFound("task_not_found", "Задача не найдена")
		}
		if err != nil {
			return err
		}
		if deletedAt != nil {
			return Unprocessable("task_deleted", "Задача удалена")
		}

		now := s.Now()
		attemptID := uuid.New()
		attemptArg := map[string]any{
			"id": attemptID.String(), "game_id": gameID.String(),
			"team_id": teamID.String(), "team_number": teamNumber,
			"task_id": taskID.String(), "task_title": taskTitle,
			"group_id": groupID, "group_name": groupName,
			"presenter_id": user.ID.String(), "presenter_username": user.Username,
			"score": in.Score, "outcome": in.Outcome, "payload": payloadVal,
			"action_id": actionID, "created_at_ms": now.UnixMilli(), "created_at": now.Format(time.RFC3339Nano),
		}
		res, err := sess.Execute(ctx, runtime.ExecuteOptions{
			Callback: "on_attempt",
			Args:     []any{attemptArg},
			Optional: true,
			ActorID:  &user.ID,
			Commit: func(ctx context.Context, tx pgx.Tx, w *runtime.TxWriter, cur *runtime.GameRow, lr *luaengine.Result) error {
				if _, err := tx.Exec(ctx, `
					INSERT INTO attempts (id, game_id, team_id, task_id, presenter_id, score, outcome, payload, action_id, created_at)
					VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb, $9, $10)`,
					attemptID, gameID, teamID, taskID, user.ID, in.Score, in.Outcome, string(payloadBytes), actionID, now); err != nil {
					return err
				}
				_, err := w.AddEvent(ctx, "core", "attempt.created", "presenters", marshalJSON(map[string]any{
					"attempt_id": attemptID, "team_id": teamID, "team_number": teamNumber,
					"task_id": taskID, "task_title": taskTitle, "group_id": groupID,
					"presenter_id": user.ID, "presenter_username": user.Username,
					"score": in.Score, "outcome": in.Outcome,
				}), &user.ID)
				return err
			},
		})
		if err != nil {
			return err
		}
		created, err := s.loadAttemptDTO(ctx, s.DB, gameID, attemptID)
		if err != nil {
			return err
		}
		result = &AttemptResult{Attempt: created, Revision: res.Revision, Created: true}
		return nil
	})
	if err != nil {
		return nil, mapError(err)
	}
	return result, nil
}

type CancelAttemptInput struct {
	Reason   string `json:"reason"`
	ActionID string `json:"action_id"`
}

// CancelAttempt calls on_attempt_cancelled and records the cancellation without deleting the attempt.
func (s *Service) CancelAttempt(ctx context.Context, gameID, attemptID uuid.UUID, user *auth.User, in CancelAttemptInput, idemKey string) (*AttemptResult, error) {
	if _, err := s.presenterRole(ctx, s.DB, gameID, user.ID); err != nil {
		return nil, err
	}
	reason := strings.TrimSpace(in.Reason)
	if len([]rune(reason)) > 500 {
		return nil, BadRequest("invalid_reason", "Причина слишком длинная")
	}
	explicitID := strings.TrimSpace(in.ActionID) != "" || strings.TrimSpace(idemKey) != ""
	actionID, err := normalizeActionID(in.ActionID, idemKey)
	if err != nil {
		return nil, err
	}
	var result *AttemptResult
	err = s.Runtime.Submit(ctx, gameID, func(ctx context.Context, sess *runtime.Session) error {
		gr, err := runtime.LoadGameRow(ctx, s.DB, gameID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return NotFound("game_not_found", "Игра не найдена")
			}
			return err
		}
		if gr.Finished {
			return Conflict("game_finished", "Игра завершена, изменения недоступны")
		}
		if gr.RuntimeError != nil {
			return &runtime.RuntimeUnavailableError{Message: *gr.RuntimeError}
		}
		attempt, err := s.loadAttemptDTO(ctx, s.DB, gameID, attemptID)
		if err != nil {
			return err
		}
		if attempt.CancelledAt != nil {
			if explicitID && attempt.CancelActionID != actionID {
				return Conflict("attempt_already_cancelled", "Попытка уже отменена другим действием")
			}
			result = &AttemptResult{Attempt: attempt, Revision: gr.Revision, Created: false}
			return nil
		}
		now := s.Now()
		attemptArg := map[string]any{
			"id": attempt.ID, "game_id": gameID.String(),
			"team_id": attempt.TeamID, "team_number": attempt.TeamNumber,
			"task_id": attempt.TaskID, "task_title": attempt.TaskTitle,
			"group_id":     attempt.GroupID,
			"presenter_id": attempt.PresenterID, "presenter_username": attempt.PresenterUsername,
			"score": attempt.Score, "outcome": attempt.Outcome, "payload": json.RawMessage(attempt.Payload),
			"created_at":      attempt.CreatedAt.Format(time.RFC3339Nano),
			"cancelled_at_ms": now.UnixMilli(), "cancelled_at": now.Format(time.RFC3339Nano),
			"cancelled_by": user.ID.String(), "cancelled_by_username": user.Username,
			"cancel_reason": reason,
		}
		res, err := sess.Execute(ctx, runtime.ExecuteOptions{
			Callback: "on_attempt_cancelled",
			Args:     []any{attemptArg},
			Optional: true,
			ActorID:  &user.ID,
			Commit: func(ctx context.Context, tx pgx.Tx, w *runtime.TxWriter, cur *runtime.GameRow, lr *luaengine.Result) error {
				cmd, err := tx.Exec(ctx, `
					UPDATE attempts SET cancelled_at = $3, cancelled_by = $4, cancel_reason = $5, cancel_action_id = $6
					WHERE id = $1 AND game_id = $2 AND cancelled_at IS NULL`,
					attemptID, gameID, now, user.ID, reason, actionID)
				if err != nil {
					return err
				}
				if cmd.RowsAffected() != 1 {
					return Conflict("attempt_already_cancelled", "Попытка уже отменена")
				}
				_, err = w.AddEvent(ctx, "core", "attempt.cancelled", "presenters", marshalJSON(map[string]any{
					"attempt_id": attemptID, "team_id": attempt.TeamID, "team_number": attempt.TeamNumber,
					"task_id": attempt.TaskID, "task_title": attempt.TaskTitle, "group_id": attempt.GroupID,
					"score": attempt.Score, "outcome": attempt.Outcome,
					"cancelled_by": user.ID, "cancelled_by_username": user.Username, "reason": reason,
				}), &user.ID)
				return err
			},
		})
		if err != nil {
			return err
		}
		updated, err := s.loadAttemptDTO(ctx, s.DB, gameID, attemptID)
		if err != nil {
			return err
		}
		result = &AttemptResult{Attempt: updated, Revision: res.Revision, Created: true}
		return nil
	})
	if err != nil {
		return nil, mapError(err)
	}
	return result, nil
}

// ---- History ----

type HistoryQuery struct {
	PresenterID *uuid.UUID
	TeamID      *uuid.UUID
	TaskID      *uuid.UUID
	EventType   string
	From        *time.Time
	To          *time.Time
	Limit       int
}

type HistoryItem struct {
	Key       string          `json:"key"`
	Kind      string          `json:"kind"`
	EventType string          `json:"event_type"`
	CreatedAt time.Time       `json:"created_at"`
	Actor     *UserRef        `json:"actor"`
	Audience  string          `json:"audience,omitempty"`
	Revision  *int64          `json:"revision,omitempty"`
	EventID   *int64          `json:"event_id,omitempty"`
	Seq       *int64          `json:"seq,omitempty"`
	Data      json.RawMessage `json:"data,omitempty"`
	Attempt   *AttemptDTO     `json:"attempt,omitempty"`
}

func (s *Service) History(ctx context.Context, gameID, userID uuid.UUID, q HistoryQuery) ([]HistoryItem, error) {
	if _, err := s.presenterRole(ctx, s.DB, gameID, userID); err != nil {
		return nil, err
	}
	if q.Limit <= 0 || q.Limit > 300 {
		q.Limit = 150
	}
	items := []HistoryItem{}

	wantCreated := q.EventType == "" || q.EventType == "attempt.created"
	wantCancelled := q.EventType == "" || q.EventType == "attempt.cancelled"
	wantEvents := q.EventType == "" || (q.EventType != "attempt.created" && q.EventType != "attempt.cancelled")

	if wantCreated || wantCancelled {
		for _, mode := range []string{"created", "cancelled"} {
			if mode == "created" && !wantCreated {
				continue
			}
			if mode == "cancelled" && !wantCancelled {
				continue
			}
			sql := attemptSelect + ` WHERE a.game_id = $1`
			args := []any{gameID}
			addArg := func(v any) string {
				args = append(args, v)
				return fmt.Sprintf("$%d", len(args))
			}
			if q.TeamID != nil {
				sql += ` AND a.team_id = ` + addArg(*q.TeamID)
			}
			if q.TaskID != nil {
				sql += ` AND a.task_id = ` + addArg(*q.TaskID)
			}
			timeCol := "a.created_at"
			actorCol := "a.presenter_id"
			if mode == "cancelled" {
				sql += ` AND a.cancelled_at IS NOT NULL`
				timeCol = "a.cancelled_at"
				actorCol = "a.cancelled_by"
			}
			if q.PresenterID != nil {
				sql += ` AND ` + actorCol + ` = ` + addArg(*q.PresenterID)
			}
			if q.From != nil {
				sql += ` AND ` + timeCol + ` >= ` + addArg(*q.From)
			}
			if q.To != nil {
				sql += ` AND ` + timeCol + ` <= ` + addArg(*q.To)
			}
			sql += ` ORDER BY ` + timeCol + ` DESC LIMIT ` + fmt.Sprint(q.Limit)
			rows, err := s.DB.Query(ctx, sql, args...)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				a, err := scanAttempt(rows)
				if err != nil {
					rows.Close()
					return nil, err
				}
				item := HistoryItem{Kind: "attempt", Attempt: a, Audience: "presenters"}
				if mode == "created" {
					item.Key = "attempt:" + a.ID + ":created"
					item.EventType = "attempt.created"
					item.CreatedAt = a.CreatedAt
					item.Actor = &UserRef{ID: a.PresenterID, Username: a.PresenterUsername, DisplayName: a.PresenterDisplayName}
				} else {
					item.Key = "attempt:" + a.ID + ":cancelled"
					item.EventType = "attempt.cancelled"
					item.CreatedAt = *a.CancelledAt
					item.Actor = a.CancelledBy
				}
				items = append(items, item)
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				return nil, err
			}
			rows.Close()
		}
	}

	if wantEvents {
		sql := `
			SELECT e.id, e.seq, e.revision, e.kind, e.type, e.audience, e.data, e.actor_user_id, u.username, u.display_name, e.created_at
			FROM game_events e LEFT JOIN users u ON u.id = e.actor_user_id
			WHERE e.game_id = $1 AND NOT (e.kind = 'core' AND e.type IN ('attempt.created', 'attempt.cancelled')) AND e.type <> 'state.snapshot'`
		args := []any{gameID}
		addArg := func(v any) string {
			args = append(args, v)
			return fmt.Sprintf("$%d", len(args))
		}
		if q.PresenterID != nil {
			sql += ` AND e.actor_user_id = ` + addArg(*q.PresenterID)
		}
		if q.TeamID != nil {
			sql += ` AND e.data->>'team_id' = ` + addArg(q.TeamID.String())
		}
		if q.TaskID != nil {
			sql += ` AND e.data->>'task_id' = ` + addArg(q.TaskID.String())
		}
		if q.EventType != "" {
			sql += ` AND e.type = ` + addArg(q.EventType)
		}
		if q.From != nil {
			sql += ` AND e.created_at >= ` + addArg(*q.From)
		}
		if q.To != nil {
			sql += ` AND e.created_at <= ` + addArg(*q.To)
		}
		sql += ` ORDER BY e.created_at DESC, e.id DESC LIMIT ` + fmt.Sprint(q.Limit)
		rows, err := s.DB.Query(ctx, sql, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id, seq, rev int64
			var kind, eventType, audience string
			var data []byte
			var actorID *uuid.UUID
			var username, displayName *string
			var createdAt time.Time
			if err := rows.Scan(&id, &seq, &rev, &kind, &eventType, &audience, &data, &actorID, &username, &displayName, &createdAt); err != nil {
				rows.Close()
				return nil, err
			}
			idv, seqv, revv := id, seq, rev
			items = append(items, HistoryItem{
				Key: fmt.Sprintf("event:%d", id), Kind: "event", EventType: eventType, CreatedAt: createdAt,
				Actor: userRefFromPtr(actorID, username, displayName), Audience: audience,
				Revision: &revv, EventID: &idv, Seq: &seqv, Data: json.RawMessage(data),
			})
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}

	sort.SliceStable(items, func(i, j int) bool {
		if !items[i].CreatedAt.Equal(items[j].CreatedAt) {
			return items[i].CreatedAt.After(items[j].CreatedAt)
		}
		return items[i].Key > items[j].Key
	})
	if len(items) > q.Limit {
		items = items[:q.Limit]
	}
	return items, nil
}
