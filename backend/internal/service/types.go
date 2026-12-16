package service

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"mathgames/backend/internal/auth"
)

// PublicGameType is the catalog entry shown to authenticated and anonymous users.
type PublicGameType struct {
	ID               string    `json:"id"`
	Name             string    `json:"name"`
	Description      string    `json:"description"`
	Version          string    `json:"version"`
	ScoringMode      string    `json:"scoring_mode"`
	QuickScores      []float64 `json:"quick_scores"`
	AllowFailed      bool      `json:"allow_failed"`
	DefaultTeamCount int       `json:"default_team_count"`
	HasSettings      bool      `json:"has_settings"`
}

func (s *Service) fillManifestType(dto *PublicGameType, typeID string) {
	if tp, ok := s.Types.Get(typeID); ok {
		m := tp.Manifest
		dto.Name = m.Name
		dto.Description = m.Description
		dto.Version = m.Version
		so := m.ScoringOptions()
		dto.QuickScores = so.QuickScores
		dto.AllowFailed = so.AllowFailed
		dto.DefaultTeamCount = so.DefaultTeamCount
		dto.HasSettings = m.Frontend.Settings != ""
	} else {
		dto.Name = typeID
		dto.QuickScores = []float64{}
		dto.AllowFailed = true
		dto.DefaultTeamCount = 4
	}
}

// ListActiveGameTypes returns registered and active game types. If activeOnly is
// false, all registered types (including inactive) are returned.
func (s *Service) ListActiveGameTypes(ctx context.Context) ([]PublicGameType, error) {
	rows, err := s.DB.Query(ctx, `SELECT type_id, scoring_mode FROM game_types WHERE active ORDER BY type_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PublicGameType{}
	for rows.Next() {
		var typeID, scoring string
		if err := rows.Scan(&typeID, &scoring); err != nil {
			return nil, err
		}
		dto := PublicGameType{ID: typeID, ScoringMode: scoring}
		s.fillManifestType(&dto, typeID)
		out = append(out, dto)
	}
	return out, rows.Err()
}

// AdminGameType describes one installed type together with its registration state.
type AdminGameType struct {
	TypeID       string     `json:"type_id"`
	Installed    bool       `json:"installed"`
	Registered   bool       `json:"registered"`
	Active       bool       `json:"active"`
	ScoringMode  string     `json:"scoring_mode"`
	Name         string     `json:"name"`
	Description  string     `json:"description"`
	Version      string     `json:"version"`
	DBVersion    string     `json:"db_version"`
	RegisteredAt *time.Time `json:"registered_at,omitempty"`
	UpdatedAt    *time.Time `json:"updated_at,omitempty"`
}

func (s *Service) ListAdminGameTypes(ctx context.Context) ([]AdminGameType, error) {
	rows, err := s.DB.Query(ctx, `SELECT type_id, scoring_mode, active, version, registered_at, updated_at FROM game_types ORDER BY type_id`)
	if err != nil {
		return nil, err
	}
	byID := map[string]AdminGameType{}
	for rows.Next() {
		var t AdminGameType
		var regAt, updAt time.Time
		if err := rows.Scan(&t.TypeID, &t.ScoringMode, &t.Active, &t.DBVersion, &regAt, &updAt); err != nil {
			rows.Close()
			return nil, err
		}
		t.Registered = true
		t.RegisteredAt = &regAt
		t.UpdatedAt = &updAt
		byID[t.TypeID] = t
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []AdminGameType{}
	for _, tp := range s.Types.List() {
		m := tp.Manifest
		t, ok := byID[m.ID]
		if !ok {
			t = AdminGameType{TypeID: m.ID, ScoringMode: m.Scoring.Interface}
			if t.ScoringMode == "" {
				t.ScoringMode = "universal"
			}
		}
		delete(byID, m.ID)
		t.Installed = true
		t.Name = m.Name
		t.Description = m.Description
		t.Version = m.Version
		out = append(out, t)
	}
	for _, t := range byID {
		// Registered in DB but no longer present in the build.
		t.Installed = false
		t.Name = t.TypeID
		out = append(out, t)
	}
	return out, nil
}

type AdminGameTypeInput struct {
	ScoringMode string `json:"scoring_mode"`
	Active      *bool  `json:"active"`
}

// AdminUpdateGameType registers or updates an installed type (scoring mode,
// activation). Deletion is intentionally not supported.
func (s *Service) AdminUpdateGameType(ctx context.Context, admin *auth.User, typeID string, in AdminGameTypeInput) (*AdminGameType, error) {
	if !admin.IsAdmin(s.Cfg.AdminGroup) {
		return nil, Forbidden("admin_required", "Требуются права администратора")
	}
	tp, ok := s.Types.Get(typeID)
	if !ok {
		return nil, NotFound("type_not_installed", "Тип игры не установлен в сборке")
	}
	mode := in.ScoringMode
	if mode == "" {
		mode = tp.Manifest.Scoring.Interface
	}
	if mode == "" {
		mode = "universal"
	}
	if mode != "universal" && mode != "custom" {
		return nil, BadRequest("invalid_scoring_mode", "scoring_mode должен быть universal или custom")
	}
	active := false
	if in.Active != nil {
		active = *in.Active
	}
	var t AdminGameType
	var regAt, updAt time.Time
	err := s.DB.QueryRow(ctx, `
		INSERT INTO game_types (type_id, scoring_mode, active, version, registered_by, registered_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, now(), now())
		ON CONFLICT (type_id) DO UPDATE SET
			scoring_mode = EXCLUDED.scoring_mode,
			active = EXCLUDED.active,
			version = EXCLUDED.version,
			updated_at = now()
		RETURNING type_id, scoring_mode, active, version, registered_at, updated_at`,
		typeID, mode, active, tp.Manifest.Version, admin.ID).
		Scan(&t.TypeID, &t.ScoringMode, &t.Active, &t.DBVersion, &regAt, &updAt)
	if err != nil {
		return nil, err
	}
	t.Installed = true
	t.Registered = true
	t.Name = tp.Manifest.Name
	t.Description = tp.Manifest.Description
	t.Version = tp.Manifest.Version
	t.RegisteredAt = &regAt
	t.UpdatedAt = &updAt
	return &t, nil
}

var _ = errors.Is
var _ = pgx.ErrNoRows
var _ = uuid.Nil
