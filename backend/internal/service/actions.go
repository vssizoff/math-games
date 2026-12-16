package service

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"mathgames/backend/internal/auth"
	"mathgames/backend/internal/luaengine"
	"mathgames/backend/internal/runtime"
)

var actionTypeRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_.:-]{0,127}$`)

type ActionInput struct {
	Type     string          `json:"type"`
	Payload  json.RawMessage `json:"payload"`
	ActionID string          `json:"action_id"`
}

type ActionRequest struct {
	Type     string         `json:"type"`
	Payload  map[string]any `json:"payload"`
	ActionID string         `json:"action_id"`
}

type ActionResponse struct {
	OK       bool   `json:"ok"`
	Result   any    `json:"result,omitempty"`
	Revision int64  `json:"revision"`
	ActionID string `json:"action_id,omitempty"`
}

// RunAction invokes on_action for a custom game action. When action_id is given,
// the response is stored and replayed on repeat requests.
func (s *Service) RunAction(ctx context.Context, gameID uuid.UUID, user *auth.User, in ActionInput, idemKey string) (*ActionResponse, error) {
	if _, err := s.presenterRole(ctx, s.DB, gameID, user.ID); err != nil {
		return nil, err
	}
	actionType := strings.TrimSpace(in.Type)
	if !actionTypeRe.MatchString(actionType) {
		return nil, BadRequest("invalid_action_type", "Некорректный тип действия")
	}
	payloadBytes := in.Payload
	if len(payloadBytes) == 0 {
		payloadBytes = json.RawMessage(`{}`)
	}
	if len(payloadBytes) > s.Limits.MaxActionBytes {
		return nil, BadRequest("payload_too_large", "Слишком большой payload действия")
	}
	var payloadVal any
	if err := json.Unmarshal(payloadBytes, &payloadVal); err != nil {
		return nil, BadRequest("invalid_payload", "payload должен быть корректным JSON")
	}
	payloadMap, ok := payloadVal.(map[string]any)
	if !ok {
		return nil, BadRequest("invalid_payload", "payload должен быть JSON-объектом")
	}
	actionID, err := normalizeActionID(in.ActionID, idemKey)
	if err != nil {
		return nil, err
	}
	explicitID := strings.TrimSpace(in.ActionID) != "" || strings.TrimSpace(idemKey) != ""

	var out *ActionResponse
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
		if explicitID {
			var body []byte
			err := s.DB.QueryRow(ctx, `SELECT response_body FROM idempotency_keys WHERE scope = $1 AND endpoint = 'action' AND key = $2`,
				gameID.String(), actionID).Scan(&body)
			if err == nil {
				var resp ActionResponse
				if json.Unmarshal(body, &resp) == nil {
					out = &resp
					return nil
				}
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		if !sess.HasCallback("on_action") {
			return Unprocessable("action_not_supported", "Тип игры не поддерживает действия")
		}
		req := ActionRequest{Type: actionType, Payload: payloadMap, ActionID: actionID}
		type resultHolder struct {
			resp *ActionResponse
		}
		holder := &resultHolder{}
		res, err := sess.Execute(ctx, runtime.ExecuteOptions{
			Callback: "on_action",
			Args:     []any{req},
			ActorID:  &user.ID,
			Commit: func(ctx context.Context, tx pgx.Tx, w *runtime.TxWriter, cur *runtime.GameRow, lr *luaengine.Result) error {
				newRev := cur.Revision
				if lr.StateChanged || lr.SettingsChanged || cur.Finished != (cur.Finished || lr.Finished) {
					newRev++
				}
				resp := &ActionResponse{OK: true, Result: lr.Value, Revision: newRev, ActionID: actionID}
				holder.resp = resp
				if _, err := w.AddEvent(ctx, "core", "action.executed", "presenters", marshalJSON(map[string]any{
					"action_type": actionType, "action_id": actionID,
				}), &user.ID); err != nil {
					return err
				}
				if explicitID {
					body, err := json.Marshal(resp)
					if err != nil {
						return err
					}
					if _, err := tx.Exec(ctx, `
						INSERT INTO idempotency_keys (scope, endpoint, key, response_status, response_body)
						VALUES ($1, 'action', $2, 200, $3::jsonb)
						ON CONFLICT (scope, endpoint, key) DO NOTHING`,
						gameID.String(), actionID, string(body)); err != nil {
						return err
					}
				}
				return nil
			},
		})
		if err != nil {
			return err
		}
		if holder.resp != nil {
			holder.resp.Revision = res.Revision
			out = holder.resp
		} else {
			out = &ActionResponse{OK: true, Result: res.Value, Revision: res.Revision, ActionID: actionID}
		}
		return nil
	})
	if err != nil {
		return nil, mapError(err)
	}
	return out, nil
}

var _ = time.Now
