package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"

	"mathgames/backend/internal/realtime"
	"mathgames/backend/internal/service"
)

var tabIDRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

type wsIncoming struct {
	Type   string `json:"type"`
	TaskID string `json:"task_id"`
	TeamID string `json:"team_id"`
	Ts     int64  `json:"ts,omitempty"`
}

type lockResultMsg struct {
	Type   string         `json:"type"`
	OK     bool           `json:"ok"`
	TaskID string         `json:"task_id"`
	TeamID string         `json:"team_id"`
	Holder *realtime.Lock `json:"holder,omitempty"`
	Error  string         `json:"error,omitempty"`
}

func sendWS(c *realtime.Client, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	c.TrySend(b)
}

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	gameID, err := uuid.Parse(q.Get("game_id"))
	if err != nil {
		writeError(w, r, service.BadRequest("invalid_game_id", "Некорректный game_id"))
		return
	}
	role := q.Get("role")
	if role != realtime.RoleClass && role != realtime.RolePresenter {
		writeError(w, r, service.BadRequest("invalid_role", "role должен быть class или presenter"))
		return
	}
	tabID := strings.TrimSpace(q.Get("tab_id"))
	if tabID == "" {
		tabID = uuid.NewString()
	}
	if !tabIDRe.MatchString(tabID) {
		writeError(w, r, service.BadRequest("invalid_tab_id", "Некорректный tab_id"))
		return
	}

	var userID uuid.UUID
	var username, displayName string
	switch role {
	case realtime.RoleClass:
		var exists bool
		if err := s.Svc.DB.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM games WHERE id = $1)`, gameID).Scan(&exists); err != nil {
			s.fail(w, r, err)
			return
		}
		if !exists {
			writeError(w, r, service.NotFound("game_not_found", "Игра не найдена"))
			return
		}
	case realtime.RolePresenter:
		u := s.optionalUser(r)
		if u == nil {
			writeJSON(w, 401, map[string]any{"error": apiError{Code: "unauthorized", Message: "Требуется авторизация"}})
			return
		}
		if _, err := s.Svc.RequirePresenter(r.Context(), gameID, u.ID); err != nil {
			s.fail(w, r, err)
			return
		}
		userID = u.ID
		username = u.Username
		displayName = u.Display()
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		s.Logger.Warn("websocket accept failed", "error", err.Error())
		return
	}
	defer conn.CloseNow()

	client := realtime.NewClient(context.Background(), gameID, role, userID, username, displayName, tabID)
	defer func() {
		s.Svc.Hub.Unregister(client)
		client.Close()
	}()
	s.Svc.Hub.Register(client)

	sendWS(client, map[string]any{
		"type":        "hello",
		"game_id":     gameID.String(),
		"role":        role,
		"tab_id":      tabID,
		"user_id":     userID.String(),
		"server_time": time.Now().UTC(),
	})
	if role == realtime.RolePresenter {
		tabs := s.Svc.Hub.PresenceTabs(gameID)
		locks := s.Svc.Hub.Locks(gameID)
		sendWS(client, map[string]any{"type": "presence", "tabs": tabs})
		sendWS(client, map[string]any{"type": "locks", "locks": locks})
	}

	// Writer goroutine: forwards queued messages and sends periodic application pings.
	go s.wsWriteLoop(conn, client, s.Cfg.WSHeartbeatInterval)

	// Reader loop with heartbeat timeout.
	heartbeatTimeout := s.Cfg.WSHeartbeatTimeout
	if heartbeatTimeout <= 0 {
		heartbeatTimeout = 40 * time.Second
	}
	for {
		readCtx, cancel := context.WithTimeout(client.Ctx(), heartbeatTimeout)
		_, data, err := conn.Read(readCtx)
		cancel()
		if err != nil {
			return
		}
		var msg wsIncoming
		if err := json.Unmarshal(data, &msg); err != nil {
			sendWS(client, map[string]any{"type": "error", "code": "invalid_message", "message": "Некорректное сообщение"})
			continue
		}
		switch msg.Type {
		case "ping":
			sendWS(client, map[string]any{"type": "pong", "ts": time.Now().UnixMilli()})
		case "pong":
			// liveness already refreshed by read
		case "lock.acquire":
			if role != realtime.RolePresenter {
				sendWS(client, lockResultMsg{Type: "lock.result", OK: false, TaskID: msg.TaskID, TeamID: msg.TeamID, Error: "forbidden"})
				continue
			}
			taskID, err1 := uuid.Parse(msg.TaskID)
			teamID, err2 := uuid.Parse(msg.TeamID)
			if err1 != nil || err2 != nil {
				sendWS(client, lockResultMsg{Type: "lock.result", OK: false, TaskID: msg.TaskID, TeamID: msg.TeamID, Error: "invalid_id"})
				continue
			}
			if err := s.Svc.ValidateLockTargets(r.Context(), gameID, taskID, teamID); err != nil {
				sendWS(client, lockResultMsg{Type: "lock.result", OK: false, TaskID: msg.TaskID, TeamID: msg.TeamID, Error: "invalid_target"})
				continue
			}
			ok, holder := s.Svc.Hub.AcquireLock(client, taskID, teamID)
			if ok {
				sendWS(client, lockResultMsg{Type: "lock.result", OK: true, TaskID: msg.TaskID, TeamID: msg.TeamID})
			} else {
				sendWS(client, lockResultMsg{Type: "lock.result", OK: false, TaskID: msg.TaskID, TeamID: msg.TeamID, Holder: holder, Error: "locked"})
			}
		case "lock.release":
			if role != realtime.RolePresenter {
				continue
			}
			taskID, err1 := uuid.Parse(msg.TaskID)
			teamID, err2 := uuid.Parse(msg.TeamID)
			if err1 != nil || err2 != nil {
				continue
			}
			s.Svc.Hub.ReleaseLock(client, taskID, teamID)
			sendWS(client, lockResultMsg{Type: "lock.result", OK: true, TaskID: msg.TaskID, TeamID: msg.TeamID})
		default:
			sendWS(client, map[string]any{"type": "error", "code": "unknown_message", "message": "Неизвестный тип сообщения"})
		}
	}
}

func (s *Server) wsWriteLoop(conn *websocket.Conn, client *realtime.Client, interval time.Duration) {
	if interval <= 0 {
		interval = 15 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	write := func(data []byte) bool {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := conn.Write(ctx, websocket.MessageText, data); err != nil {
			return false
		}
		return true
	}
	pingPayload := []byte(`{"type":"ping"}`)
	for {
		select {
		case <-client.Done():
			_ = conn.Close(websocket.StatusNormalClosure, "closing")
			_ = conn.CloseNow()
			return
		case msg := <-client.Send():
			if !write(msg) {
				client.Close()
				_ = conn.CloseNow()
				return
			}
		case <-ticker.C:
			if !write(pingPayload) {
				client.Close()
				_ = conn.CloseNow()
				return
			}
		}
	}
}
