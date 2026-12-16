package service

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"mathgames/backend/internal/auth"
	"mathgames/backend/internal/realtime"
	"mathgames/backend/internal/runtime"
)

type JoinRequestDTO struct {
	ID          string    `json:"id"`
	UserID      string    `json:"user_id,omitempty"`
	Username    string    `json:"username,omitempty"`
	DisplayName string    `json:"display_name,omitempty"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"created_at"`
}

type PresenterDTO struct {
	UserID      string                 `json:"user_id"`
	Username    string                 `json:"username"`
	DisplayName string                 `json:"display_name"`
	Role        string                 `json:"role"`
	IsCreator   bool                   `json:"is_creator"`
	CreatedAt   time.Time              `json:"created_at"`
	Tabs        []realtime.TabPresence `json:"tabs"`
}

type PresentersResult struct {
	Presenters []PresenterDTO   `json:"presenters"`
	Requests   []JoinRequestDTO `json:"requests"`
}

type AccessResult struct {
	IsPresenter bool            `json:"is_presenter"`
	IsCreator   bool            `json:"is_creator"`
	Request     *JoinRequestDTO `json:"request"`
	Game        *GameDTO        `json:"game"`
	ScoringMode string          `json:"scoring_mode"`
}

// GetAccess tells an authenticated user whether they are a presenter and the
// state of their latest access request.
func (s *Service) GetAccess(ctx context.Context, gameID, userID uuid.UUID) (*AccessResult, error) {
	_, dto, err := s.loadGameDTO(ctx, s.DB, gameID)
	if err != nil {
		return nil, err
	}
	out := &AccessResult{Game: dto, ScoringMode: dto.ScoringMode}
	var role string
	err = s.DB.QueryRow(ctx, `SELECT role FROM game_presenters WHERE game_id = $1 AND user_id = $2`, gameID, userID).Scan(&role)
	if err == nil {
		out.IsPresenter = true
		out.IsCreator = role == "creator"
		return out, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	var req JoinRequestDTO
	var reqID uuid.UUID
	err = s.DB.QueryRow(ctx, `
		SELECT id, status, created_at FROM presenter_join_requests
		WHERE game_id = $1 AND user_id = $2 ORDER BY created_at DESC LIMIT 1`, gameID, userID).
		Scan(&reqID, &req.Status, &req.CreatedAt)
	if err == nil {
		req.ID = reqID.String()
		req.UserID = userID.String()
		out.Request = &req
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	return out, nil
}

// RequestAccess creates (or returns an existing) pending presenter request.
// If the user already is a presenter, AlreadyPresenter is reported.
func (s *Service) RequestAccess(ctx context.Context, gameID, userID uuid.UUID, user *auth.User) (*JoinRequestDTO, bool, error) {
	var exists bool
	if err := s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM games WHERE id = $1)`, gameID).Scan(&exists); err != nil {
		return nil, false, err
	}
	if !exists {
		return nil, false, NotFound("game_not_found", "Игра не найдена")
	}
	if err := s.ensureEditable(ctx, s.DB, gameID); err != nil {
		return nil, false, err
	}
	var role string
	err := s.DB.QueryRow(ctx, `SELECT role FROM game_presenters WHERE game_id = $1 AND user_id = $2`, gameID, userID).Scan(&role)
	if err == nil {
		return nil, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, false, err
	}
	// Existing pending request?
	var req JoinRequestDTO
	var reqID uuid.UUID
	err = s.DB.QueryRow(ctx, `
		SELECT id, status, created_at FROM presenter_join_requests
		WHERE game_id = $1 AND user_id = $2 AND status = 'pending'`, gameID, userID).
		Scan(&reqID, &req.Status, &req.CreatedAt)
	if err == nil {
		req.ID = reqID.String()
		req.UserID = userID.String()
		req.Username = user.Username
		req.DisplayName = user.Display()
		return &req, false, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, false, err
	}

	now := s.Now()
	newID := uuid.New()
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `INSERT INTO presenter_join_requests (id, game_id, user_id, status, created_at) VALUES ($1, $2, $3, 'pending', $4)`,
		newID, gameID, userID, now); err != nil {
		return nil, false, err
	}
	var rev int64
	if err := tx.QueryRow(ctx, `SELECT state_revision FROM games WHERE id = $1`, gameID).Scan(&rev); err != nil {
		return nil, false, err
	}
	w, err := runtime.NewTxWriter(ctx, tx, gameID, rev, now)
	if err != nil {
		return nil, false, err
	}
	if _, err := w.AddEvent(ctx, "core", "presenters.requested", "presenters", marshalJSON(map[string]any{
		"request_id": newID, "user_id": userID, "username": user.Username, "display_name": user.Display(),
	}), &userID); err != nil {
		return nil, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, false, err
	}
	if w.HasOutbox {
		s.NotifyOutbox()
	}
	return &JoinRequestDTO{
		ID: newID.String(), UserID: userID.String(), Username: user.Username, DisplayName: user.Display(),
		Status: "pending", CreatedAt: now,
	}, false, nil
}

func (s *Service) ListPresenters(ctx context.Context, gameID, userID uuid.UUID) (*PresentersResult, error) {
	if _, err := s.presenterRole(ctx, s.DB, gameID, userID); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(ctx, `
		SELECT p.user_id, u.username, u.display_name, p.role, p.created_at
		FROM game_presenters p JOIN users u ON u.id = p.user_id
		WHERE p.game_id = $1
		ORDER BY (p.role = 'creator') DESC, p.created_at`, gameID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tabsByUser := map[string][]realtime.TabPresence{}
	for _, tab := range s.Hub.PresenceTabs(gameID) {
		tabsByUser[tab.UserID.String()] = append(tabsByUser[tab.UserID.String()], tab)
	}
	out := &PresentersResult{Presenters: []PresenterDTO{}, Requests: []JoinRequestDTO{}}
	for rows.Next() {
		var p PresenterDTO
		var uid uuid.UUID
		if err := rows.Scan(&uid, &p.Username, &p.DisplayName, &p.Role, &p.CreatedAt); err != nil {
			return nil, err
		}
		p.UserID = uid.String()
		p.IsCreator = p.Role == "creator"
		p.Tabs = tabsByUser[p.UserID]
		if p.Tabs == nil {
			p.Tabs = []realtime.TabPresence{}
		}
		out.Presenters = append(out.Presenters, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()

	qrows, err := s.DB.Query(ctx, `
		SELECT r.id, r.user_id, u.username, u.display_name, r.status, r.created_at
		FROM presenter_join_requests r JOIN users u ON u.id = r.user_id
		WHERE r.game_id = $1 AND r.status = 'pending'
		ORDER BY r.created_at`, gameID)
	if err != nil {
		return nil, err
	}
	defer qrows.Close()
	for qrows.Next() {
		var req JoinRequestDTO
		var rid, uid uuid.UUID
		if err := qrows.Scan(&rid, &uid, &req.Username, &req.DisplayName, &req.Status, &req.CreatedAt); err != nil {
			return nil, err
		}
		req.ID = rid.String()
		req.UserID = uid.String()
		out.Requests = append(out.Requests, req)
	}
	return out, qrows.Err()
}

func (s *Service) DecideJoinRequest(ctx context.Context, gameID, requestID, actorID uuid.UUID, approve bool) error {
	if _, err := s.presenterRole(ctx, s.DB, gameID, actorID); err != nil {
		return err
	}
	now := s.Now()
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var reqUser uuid.UUID
	var status string
	err = tx.QueryRow(ctx, `SELECT user_id, status FROM presenter_join_requests WHERE id = $1 AND game_id = $2 FOR UPDATE`, requestID, gameID).
		Scan(&reqUser, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return NotFound("request_not_found", "Запрос не найден")
	}
	if err != nil {
		return err
	}
	if status != "pending" {
		return Conflict("request_already_decided", "Запрос уже обработан")
	}
	newStatus := "rejected"
	if approve {
		newStatus = "approved"
	}
	if _, err := tx.Exec(ctx, `UPDATE presenter_join_requests SET status = $2, decided_by = $3, decided_at = $4 WHERE id = $1`,
		requestID, newStatus, actorID, now); err != nil {
		return err
	}
	if approve {
		if _, err := tx.Exec(ctx, `INSERT INTO game_presenters (game_id, user_id, role, created_at) VALUES ($1, $2, 'presenter', $3) ON CONFLICT (game_id, user_id) DO NOTHING`,
			gameID, reqUser, now); err != nil {
			return err
		}
	}
	var username, displayName string
	_ = tx.QueryRow(ctx, `SELECT username, display_name FROM users WHERE id = $1`, reqUser).Scan(&username, &displayName)
	var rev int64
	if err := tx.QueryRow(ctx, `SELECT state_revision FROM games WHERE id = $1`, gameID).Scan(&rev); err != nil {
		return err
	}
	w, err := runtime.NewTxWriter(ctx, tx, gameID, rev, now)
	if err != nil {
		return err
	}
	eventType := "presenters.changed"
	data := map[string]any{"action": newStatus, "request_id": requestID, "user_id": reqUser, "username": username, "display_name": displayName}
	if !approve {
		eventType = "presenters.request.decided"
	}
	if _, err := w.AddEvent(ctx, "core", eventType, "presenters", marshalJSON(data), &actorID); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	if w.HasOutbox {
		s.NotifyOutbox()
	}
	return nil
}

func (s *Service) RemovePresenter(ctx context.Context, gameID, targetID, actorID uuid.UUID) error {
	if _, err := s.presenterRole(ctx, s.DB, gameID, actorID); err != nil {
		return err
	}
	now := s.Now()
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var role string
	err = tx.QueryRow(ctx, `SELECT role FROM game_presenters WHERE game_id = $1 AND user_id = $2 FOR UPDATE`, gameID, targetID).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		return NotFound("presenter_not_found", "Ведущий не найден")
	}
	if err != nil {
		return err
	}
	if role == "creator" {
		return Forbidden("cannot_remove_creator", "Нельзя удалить создателя игры")
	}
	if _, err := tx.Exec(ctx, `DELETE FROM game_presenters WHERE game_id = $1 AND user_id = $2`, gameID, targetID); err != nil {
		return err
	}
	var username, displayName string
	_ = tx.QueryRow(ctx, `SELECT username, display_name FROM users WHERE id = $1`, targetID).Scan(&username, &displayName)
	var rev int64
	if err := tx.QueryRow(ctx, `SELECT state_revision FROM games WHERE id = $1`, gameID).Scan(&rev); err != nil {
		return err
	}
	w, err := runtime.NewTxWriter(ctx, tx, gameID, rev, now)
	if err != nil {
		return err
	}
	if _, err := w.AddEvent(ctx, "core", "presenters.changed", "presenters", marshalJSON(map[string]any{
		"action": "removed", "user_id": targetID, "username": username, "display_name": displayName,
	}), &actorID); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	if w.HasOutbox {
		s.NotifyOutbox()
	}
	s.Hub.KickPresenter(gameID, targetID)
	return nil
}
