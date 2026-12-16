package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Querier is implemented by *pgxpool.Pool and pgx.Tx.
type Querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// GameRow is a materialized row of the games table.
type GameRow struct {
	ID             uuid.UUID
	Name           string
	TypeID         string
	LogicVersion   string
	CreatedBy      uuid.UUID
	Finished       bool
	FinishedAt     *time.Time
	Settings       []byte
	PluginState    []byte
	Revision       int64
	RuntimeError   *string
	RuntimeErrorAt *time.Time
	CreatedAt      time.Time
}

// LoadGameRow reads a game row using the given querier.
func LoadGameRow(ctx context.Context, q Querier, gameID uuid.UUID) (*GameRow, error) {
	row := q.QueryRow(ctx, `
		SELECT id, name, type_id, logic_version, created_by, finished, finished_at,
		       settings, plugin_state, state_revision, runtime_error, runtime_error_at, created_at
		FROM games WHERE id = $1`, gameID)
	var g GameRow
	err := row.Scan(&g.ID, &g.Name, &g.TypeID, &g.LogicVersion, &g.CreatedBy, &g.Finished, &g.FinishedAt,
		&g.Settings, &g.PluginState, &g.Revision, &g.RuntimeError, &g.RuntimeErrorAt, &g.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &g, nil
}

// EventRow is a persisted game event.
type EventRow struct {
	ID          int64
	GameID      uuid.UUID
	Seq         int64
	Revision    int64
	Kind        string
	Type        string
	Audience    string
	Data        []byte
	ActorUserID *uuid.UUID
	CreatedAt   time.Time
}

// TxWriter appends events (and outbox entries for non-internal events inside a
// SQL transaction, allocating per-game sequence numbers.
type TxWriter struct {
	tx        pgx.Tx
	GameID    uuid.UUID
	Revision  int64
	NextSeq   int64
	HasOutbox bool
	Now       time.Time
}

func NewTxWriter(ctx context.Context, tx pgx.Tx, gameID uuid.UUID, revision int64, now time.Time) (*TxWriter, error) {
	var maxSeq int64
	if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(seq), 0) FROM game_events WHERE game_id = $1`, gameID).Scan(&maxSeq); err != nil {
		return nil, fmt.Errorf("next event seq: %w", err)
	}
	return &TxWriter{tx: tx, GameID: gameID, Revision: revision, NextSeq: maxSeq, Now: now}, nil
}

// AddEvent inserts a game event and, for public/presenters audiences, an outbox row.
func (w *TxWriter) AddEvent(ctx context.Context, kind, eventType, audience string, data []byte, actor *uuid.UUID) (*EventRow, error) {
	switch kind {
	case "lua", "core", "audit", "system":
	default:
		return nil, fmt.Errorf("invalid event kind %q", kind)
	}
	switch audience {
	case "public", "presenters", "internal":
	default:
		return nil, fmt.Errorf("invalid event audience %q", audience)
	}
	if len(data) == 0 {
		data = []byte("{}")
	}
	if !json.Valid(data) {
		return nil, fmt.Errorf("event data is not valid JSON")
	}
	w.NextSeq++
	ev := &EventRow{
		GameID:      w.GameID,
		Seq:         w.NextSeq,
		Revision:    w.Revision,
		Kind:        kind,
		Type:        eventType,
		Audience:    audience,
		Data:        data,
		ActorUserID: actor,
		CreatedAt:   w.Now,
	}
	err := w.tx.QueryRow(ctx, `
		INSERT INTO game_events (game_id, seq, revision, kind, type, audience, data, actor_user_id, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8, $9)
		RETURNING id, created_at`,
		w.GameID, ev.Seq, ev.Revision, ev.Kind, ev.Type, ev.Audience, string(ev.Data), ev.ActorUserID, w.Now,
	).Scan(&ev.ID, &ev.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("insert game event: %w", err)
	}
	if audience != "internal" {
		if _, err := w.tx.Exec(ctx, `INSERT INTO event_outbox (event_id) VALUES ($1)`, ev.ID); err != nil {
			return nil, fmt.Errorf("insert outbox: %w", err)
		}
		w.HasOutbox = true
	}
	return ev, nil
}
