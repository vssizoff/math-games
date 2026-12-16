package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/url"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"mathgames/backend/internal/auth"
	"mathgames/backend/internal/storage"
)

type FileDTO struct {
	ID           string    `json:"id"`
	MaterialID   string    `json:"material_id"`
	OriginalName string    `json:"original_name"`
	ContentType  string    `json:"content_type"`
	SizeBytes    int64     `json:"size_bytes"`
	URL          string    `json:"url"`
	CreatedAt    time.Time `json:"created_at"`
}

type MaterialDTO struct {
	ID         string    `json:"id"`
	GameID     string    `json:"game_id"`
	TargetType string    `json:"target_type"`
	TargetID   *string   `json:"target_id"`
	Body       string    `json:"body"`
	CreatedBy  *UserRef  `json:"created_by"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
	Files      []FileDTO `json:"files"`
}

func fileURL(gameID uuid.UUID, fileID uuid.UUID) string {
	return "/api/games/" + gameID.String() + "/files/" + fileID.String()
}

func (s *Service) loadMaterial(ctx context.Context, gameID, materialID uuid.UUID) (*MaterialDTO, error) {
	var m MaterialDTO
	var id, gid, creatorID uuid.UUID
	var targetID *uuid.UUID
	var username, displayName string
	err := s.DB.QueryRow(ctx, `
		SELECT m.id, m.game_id, m.target_type, m.target_id, m.body, m.created_by, u.username, u.display_name, m.created_at, m.updated_at
		FROM materials m JOIN users u ON u.id = m.created_by
		WHERE m.game_id = $1 AND m.id = $2`, gameID, materialID).
		Scan(&id, &gid, &m.TargetType, &targetID, &m.Body, &creatorID, &username, &displayName, &m.CreatedAt, &m.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, NotFound("material_not_found", "Материал не найден")
	}
	if err != nil {
		return nil, err
	}
	m.ID = id.String()
	m.GameID = gid.String()
	if targetID != nil {
		t := targetID.String()
		m.TargetID = &t
	}
	m.CreatedBy = &UserRef{ID: creatorID.String(), Username: username, DisplayName: displayName}
	m.Files, err = s.listFiles(ctx, gameID, materialID)
	if err != nil {
		return nil, err
	}
	return &m, nil
}

func (s *Service) listFiles(ctx context.Context, gameID, materialID uuid.UUID) ([]FileDTO, error) {
	rows, err := s.DB.Query(ctx, `
		SELECT id, material_id, original_name, content_type, size_bytes, created_at
		FROM files WHERE game_id = $1 AND material_id = $2 ORDER BY created_at, id`, gameID, materialID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FileDTO{}
	for rows.Next() {
		var f FileDTO
		var id, mid uuid.UUID
		if err := rows.Scan(&id, &mid, &f.OriginalName, &f.ContentType, &f.SizeBytes, &f.CreatedAt); err != nil {
			return nil, err
		}
		f.ID = id.String()
		f.MaterialID = mid.String()
		f.URL = fileURL(gameID, id)
		out = append(out, f)
	}
	return out, rows.Err()
}

// ListMaterials returns all materials of a game or of one target (group/task).
// Presenter-only; never called from class routes.
func (s *Service) ListMaterials(ctx context.Context, gameID, userID uuid.UUID, targetType string, targetID *uuid.UUID) ([]MaterialDTO, error) {
	if _, err := s.presenterRole(ctx, s.DB, gameID, userID); err != nil {
		return nil, err
	}
	if targetType == "" {
		targetType = "task"
	}
	if targetType != "game" && targetType != "group" && targetType != "task" {
		return nil, BadRequest("invalid_target_type", "target_type должен быть game, group или task")
	}
	var rows pgx.Rows
	var err error
	if targetType == "game" {
		rows, err = s.DB.Query(ctx, `
			SELECT m.id FROM materials m WHERE m.game_id = $1 AND m.target_type = 'game' AND m.target_id IS NULL
			ORDER BY m.created_at, m.id`, gameID)
	} else {
		if targetID == nil {
			return nil, BadRequest("invalid_target_id", "Необходимо указать target_id")
		}
		rows, err = s.DB.Query(ctx, `
			SELECT m.id FROM materials m WHERE m.game_id = $1 AND m.target_type = $2 AND m.target_id = $3
			ORDER BY m.created_at, m.id`, gameID, targetType, *targetID)
	}
	if err != nil {
		return nil, err
	}
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]MaterialDTO, 0, len(ids))
	for _, id := range ids {
		m, err := s.loadMaterial(ctx, gameID, id)
		if err != nil {
			return nil, err
		}
		out = append(out, *m)
	}
	return out, nil
}

type MaterialInput struct {
	TargetType string  `json:"target_type"`
	TargetID   *string `json:"target_id"`
	Body       string  `json:"body"`
}

func (s *Service) validateMaterialTarget(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, gameID uuid.UUID, targetType string, targetID *string) (*uuid.UUID, error) {
	switch targetType {
	case "game":
		if targetID != nil && *targetID != "" {
			return nil, BadRequest("invalid_target_id", "Для материала игры target_id не указывается")
		}
		return nil, nil
	case "group", "task":
		if targetID == nil || strings.TrimSpace(*targetID) == "" {
			return nil, BadRequest("invalid_target_id", "Необходимо указать target_id")
		}
		id, err := parseUUIDParam(*targetID)
		if err != nil {
			return nil, BadRequest("invalid_target_id", "Некорректный target_id")
		}
		var exists bool
		if targetType == "group" {
			err = q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM task_groups WHERE id = $1 AND game_id = $2)`, id, gameID).Scan(&exists)
		} else {
			err = q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM tasks WHERE id = $1 AND game_id = $2)`, id, gameID).Scan(&exists)
		}
		if err != nil {
			return nil, err
		}
		if !exists {
			return nil, NotFound("target_not_found", "Цель материала не найдена")
		}
		return &id, nil
	default:
		return nil, BadRequest("invalid_target_type", "target_type должен быть game, group или task")
	}
}

func (s *Service) validateMaterialBody(body string) (string, error) {
	limit := s.Cfg.MaxMaterialBodySize
	if limit <= 0 {
		limit = 1024 * 1024
	}
	if int64(len(body)) > limit {
		return "", BadRequest("body_too_large", "Текст материала слишком большой")
	}
	if !utf8.ValidString(body) {
		return "", BadRequest("invalid_body", "Текст материала должен быть в UTF-8")
	}
	return body, nil
}

func (s *Service) CreateMaterial(ctx context.Context, gameID uuid.UUID, user *auth.User, in MaterialInput) (*MaterialDTO, error) {
	if _, err := s.presenterRole(ctx, s.DB, gameID, user.ID); err != nil {
		return nil, err
	}
	if err := s.ensureEditable(ctx, s.DB, gameID); err != nil {
		return nil, err
	}
	body, err := s.validateMaterialBody(in.Body)
	if err != nil {
		return nil, err
	}
	targetID, err := s.validateMaterialTarget(ctx, s.DB, gameID, in.TargetType, in.TargetID)
	if err != nil {
		return nil, err
	}
	id := uuid.New()
	now := s.Now()
	if _, err := s.DB.Exec(ctx, `
		INSERT INTO materials (id, game_id, target_type, target_id, body, created_by, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $7)`,
		id, gameID, in.TargetType, targetID, body, user.ID, now); err != nil {
		return nil, err
	}
	return s.loadMaterial(ctx, gameID, id)
}

func (s *Service) UpdateMaterial(ctx context.Context, gameID, materialID uuid.UUID, user *auth.User, body string) (*MaterialDTO, error) {
	if _, err := s.presenterRole(ctx, s.DB, gameID, user.ID); err != nil {
		return nil, err
	}
	if err := s.ensureEditable(ctx, s.DB, gameID); err != nil {
		return nil, err
	}
	body, err := s.validateMaterialBody(body)
	if err != nil {
		return nil, err
	}
	cmd, err := s.DB.Exec(ctx, `UPDATE materials SET body = $3, updated_at = now() WHERE id = $1 AND game_id = $2`, materialID, gameID, body)
	if err != nil {
		return nil, err
	}
	if cmd.RowsAffected() != 1 {
		return nil, NotFound("material_not_found", "Материал не найден")
	}
	return s.loadMaterial(ctx, gameID, materialID)
}

func (s *Service) DeleteMaterial(ctx context.Context, gameID, materialID uuid.UUID, user *auth.User) error {
	if _, err := s.presenterRole(ctx, s.DB, gameID, user.ID); err != nil {
		return err
	}
	if err := s.ensureEditable(ctx, s.DB, gameID); err != nil {
		return err
	}
	rows, err := s.DB.Query(ctx, `SELECT storage_key FROM files WHERE game_id = $1 AND material_id = $2`, gameID, materialID)
	if err != nil {
		return err
	}
	var keys []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			rows.Close()
			return err
		}
		keys = append(keys, key)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	cmd, err := s.DB.Exec(ctx, `DELETE FROM materials WHERE id = $1 AND game_id = $2`, materialID, gameID)
	if err != nil {
		return err
	}
	if cmd.RowsAffected() != 1 {
		return NotFound("material_not_found", "Материал не найден")
	}
	for _, key := range keys {
		if err := s.Files.Delete(gameID, key); err != nil {
			s.Logger.Warn("delete material file failed", "game_id", gameID, "error", err.Error())
		}
	}
	return nil
}

type UploadedFile struct {
	Filename string
	Data     []byte
}

func sanitizeOriginalName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = filepath.Base(name)
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == '/' || r == '\\' {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		name = "file"
	}
	runes := []rune(name)
	if len(runes) > 200 {
		name = string(runes[:200])
	}
	return name
}

func (s *Service) requirePresentereditable(ctx context.Context, gameID, userID uuid.UUID) error {
	if _, err := s.presenterRole(ctx, s.DB, gameID, userID); err != nil {
		return err
	}
	return s.ensureEditable(ctx, s.DB, gameID)
}

// AddMaterialFiles validates and stores uploaded images for a material.
func (s *Service) AddMaterialFiles(ctx context.Context, gameID, materialID uuid.UUID, user *auth.User, uploads []UploadedFile) ([]FileDTO, error) {
	if err := s.requirePresentereditable(ctx, gameID, user.ID); err != nil {
		return nil, err
	}
	var exists bool
	if err := s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM materials WHERE id = $1 AND game_id = $2)`, materialID, gameID).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, NotFound("material_not_found", "Материал не найден")
	}
	if len(uploads) == 0 {
		return nil, BadRequest("no_files", "Файлы не переданы")
	}
	if len(uploads) > s.Cfg.MaxUploadFiles {
		return nil, BadRequest("too_many_files", fmt.Sprintf("Не более %d файлов за один запрос", s.Cfg.MaxUploadFiles))
	}
	type validated struct {
		name        string
		contentType string
		key         string
		data        []byte
	}
	var items []validated
	var saved []string
	cleanup := func() {
		for _, k := range saved {
			_ = s.Files.Delete(gameID, k)
		}
	}
	for _, up := range uploads {
		if int64(len(up.Data)) == 0 {
			cleanup()
			return nil, BadRequest("empty_file", "Пустой файл")
		}
		if int64(len(up.Data)) > s.Cfg.MaxUploadBytes {
			cleanup()
			return nil, BadRequest("file_too_large", "Файл превышает допустимый размер")
		}
		ct, ok := storage.DetectImage(up.Data)
		if !ok {
			cleanup()
			return nil, Unprocessable("unsupported_file_type", "Поддерживаются только изображения PNG, JPEG и WebP")
		}
		ext := ".bin"
		switch ct {
		case "image/png":
			ext = ".png"
		case "image/jpeg":
			ext = ".jpg"
		case "image/webp":
			ext = ".webp"
		}
		key := uuid.NewString() + ext
		if err := s.Files.Save(gameID, key, up.Data); err != nil {
			cleanup()
			return nil, fmt.Errorf("save file: %w", err)
		}
		saved = append(saved, key)
		items = append(items, validated{name: sanitizeOriginalName(up.Filename), contentType: ct, key: key, data: up.Data})
	}

	now := s.Now()
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		cleanup()
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var lockedID uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT id FROM games WHERE id = $1 AND finished = false FOR UPDATE`, gameID).Scan(&lockedID); err != nil {
		cleanup()
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, Conflict("game_finished", "Игра завершена, изменения недоступны")
		}
		return nil, err
	}
	for _, it := range items {
		if _, err := tx.Exec(ctx, `
			INSERT INTO files (id, game_id, material_id, storage_key, original_name, content_type, size_bytes, created_by, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
			uuid.New(), gameID, materialID, it.key, it.name, it.contentType, int64(len(it.data)), user.ID, now); err != nil {
			cleanup()
			return nil, err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE materials SET updated_at = $2 WHERE id = $1`, materialID, now); err != nil {
		cleanup()
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		cleanup()
		return nil, err
	}
	return s.listFiles(ctx, gameID, materialID)
}

type StoredFile struct {
	Path         string
	OriginalName string
	ContentType  string
	SizeBytes    int64
}

// OpenFile resolves a file for a presenter-authorized download.
func (s *Service) OpenFile(ctx context.Context, gameID, fileID, userID uuid.UUID) (*StoredFile, io.ReadCloser, error) {
	if _, err := s.presenterRole(ctx, s.DB, gameID, userID); err != nil {
		return nil, nil, err
	}
	var key, name, ct string
	var size int64
	err := s.DB.QueryRow(ctx, `SELECT storage_key, original_name, content_type, size_bytes FROM files WHERE id = $1 AND game_id = $2`, fileID, gameID).
		Scan(&key, &name, &ct, &size)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, NotFound("file_not_found", "Файл не найден")
	}
	if err != nil {
		return nil, nil, err
	}
	f, err := s.Files.Open(gameID, key)
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil, nil, NotFound("file_not_found", "Файл не найден")
		}
		return nil, nil, NotFound("file_not_found", "Файл не найден на диске")
	}
	return &StoredFile{OriginalName: name, ContentType: ct, SizeBytes: size}, f, nil
}

func (s *Service) DeleteFile(ctx context.Context, gameID, fileID, userID uuid.UUID) error {
	if err := s.requirePresentereditable(ctx, gameID, userID); err != nil {
		return err
	}
	var key, materialID string
	err := s.DB.QueryRow(ctx, `DELETE FROM files WHERE id = $1 AND game_id = $2 RETURNING storage_key, material_id::text`, fileID, gameID).Scan(&key, &materialID)
	if errors.Is(err, pgx.ErrNoRows) {
		return NotFound("file_not_found", "Файл не найден")
	}
	if err != nil {
		return err
	}
	_, _ = s.DB.Exec(ctx, `UPDATE materials SET updated_at = now() WHERE id = $1`, materialID)
	if err := s.Files.Delete(gameID, key); err != nil {
		s.Logger.Warn("delete file from disk failed", "game_id", gameID, "error", err.Error())
	}
	return nil
}

// ContentDisposition builds an inline Content-Disposition header safely.
func ContentDisposition(name string) string {
	ascii := mime.FormatMediaType("inline", map[string]string{"filename": name})
	if ascii == "" {
		ascii = "inline"
	}
	return ascii + "; filename*=UTF-8''" + url.PathEscape(name)
}
