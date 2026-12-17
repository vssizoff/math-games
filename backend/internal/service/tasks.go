package service

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"mathgames/backend/internal/luaengine"
	"mathgames/backend/internal/runtime"
)

type TeamDTO struct {
	ID     string `json:"id"`
	Number int    `json:"number"`
	Active bool   `json:"active"`
}

type GroupDTO struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	IsDefault bool      `json:"is_default"`
	CreatedAt time.Time `json:"created_at"`
}

type TaskDTO struct {
	ID        string     `json:"id"`
	Title     string     `json:"title"`
	GroupID   string     `json:"group_id"`
	Position  int        `json:"position"`
	MaxScore  int        `json:"max_score"`
	DeletedAt *time.Time `json:"deleted_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
}

type TasksResult struct {
	Groups []GroupDTO `json:"groups"`
	Tasks  []TaskDTO  `json:"tasks"`
}

func (s *Service) ListTeams(ctx context.Context, gameID, userID uuid.UUID) ([]TeamDTO, error) {
	if _, err := s.presenterRole(ctx, s.DB, gameID, userID); err != nil {
		return nil, err
	}
	return s.queryTeams(ctx, gameID)
}

func (s *Service) queryTeams(ctx context.Context, gameID uuid.UUID) ([]TeamDTO, error) {
	rows, err := s.DB.Query(ctx, `SELECT id, number, active FROM teams WHERE game_id = $1 ORDER BY number`, gameID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TeamDTO{}
	for rows.Next() {
		var id uuid.UUID
		var t TeamDTO
		if err := rows.Scan(&id, &t.Number, &t.Active); err != nil {
			return nil, err
		}
		t.ID = id.String()
		out = append(out, t)
	}
	return out, rows.Err()
}

// SetTeamCount changes N in 1..N, activating/deactivating existing team rows and
// notifying Lua through on_core_event("teams.count_changed").
func (s *Service) SetTeamCount(ctx context.Context, gameID, userID uuid.UUID, count int) ([]TeamDTO, int64, error) {
	if _, err := s.presenterRole(ctx, s.DB, gameID, userID); err != nil {
		return nil, 0, err
	}
	if count < 1 || count > 100 {
		return nil, 0, BadRequest("invalid_team_count", "Количество команд должно быть от 1 до 100")
	}
	var rev int64
	err := s.Runtime.Submit(ctx, gameID, func(ctx context.Context, sess *runtime.Session) error {
		gr, err := runtime.LoadGameRow(ctx, s.DB, gameID)
		if err != nil {
			return err
		}
		if gr.Finished {
			return Conflict("game_finished", "Игра завершена, изменения недоступны")
		}
		rows, err := s.DB.Query(ctx, `SELECT id, number, active FROM teams WHERE game_id = $1 ORDER BY number`, gameID)
		if err != nil {
			return err
		}
		type teamRow struct {
			id     uuid.UUID
			number int
			active bool
		}
		byNum := map[int]teamRow{}
		for rows.Next() {
			var tr teamRow
			if err := rows.Scan(&tr.id, &tr.number, &tr.active); err != nil {
				rows.Close()
				return err
			}
			byNum[tr.number] = tr
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		changed := false
		for n := 1; n <= count; n++ {
			tr, ok := byNum[n]
			if !ok || !tr.active {
				changed = true
			}
		}
		for n, tr := range byNum {
			if n > count && tr.active {
				changed = true
			}
		}
		if !changed {
			rev = gr.Revision
			return nil
		}
		eventTeams := make([]map[string]any, 0, count)
		for n := 1; n <= count; n++ {
			id := uuid.New()
			if tr, ok := byNum[n]; ok {
				id = tr.id
			}
			eventTeams = append(eventTeams, map[string]any{"id": id.String(), "number": n})
		}
		eventData := map[string]any{"count": count, "teams": eventTeams}
		res, err := sess.Execute(ctx, runtime.ExecuteOptions{
			Callback: "on_core_event",
			Args: []any{map[string]any{
				"type": "teams.count_changed",
				"data": eventData,
			}},
			Optional: true,
			ActorID:  &userID,
			Commit: func(ctx context.Context, tx pgx.Tx, w *runtime.TxWriter, cur *runtime.GameRow, lr *luaengine.Result) error {
				for n := 1; n <= count; n++ {
					if tr, ok := byNum[n]; ok {
						if _, err := tx.Exec(ctx, `UPDATE teams SET active = true WHERE id = $1`, tr.id); err != nil {
							return err
						}
					} else {
						id := uuid.New()
						// Use the same id as in the event payload.
						for _, et := range eventTeams {
							if et["number"] == n {
								id = uuid.MustParse(et["id"].(string))
							}
						}
						if _, err := tx.Exec(ctx, `INSERT INTO teams (id, game_id, number, active) VALUES ($1, $2, $3, true)`, id, gameID, n); err != nil {
							return err
						}
					}
				}
				if _, err := tx.Exec(ctx, `UPDATE teams SET active = false WHERE game_id = $1 AND number > $2`, gameID, count); err != nil {
					return err
				}
				_, err := w.AddEvent(ctx, "core", "teams.count_changed", "presenters", marshalJSON(eventData), &userID)
				return err
			},
		})
		if err != nil {
			return err
		}
		rev = res.Revision
		return nil
	})
	if err != nil {
		return nil, 0, mapError(err)
	}
	teams, err := s.queryTeams(ctx, gameID)
	if err != nil {
		return nil, 0, err
	}
	return teams, rev, nil
}

func (s *Service) ListTasks(ctx context.Context, gameID, userID uuid.UUID, includeDeleted bool) (*TasksResult, error) {
	if _, err := s.presenterRole(ctx, s.DB, gameID, userID); err != nil {
		return nil, err
	}
	out := &TasksResult{Groups: []GroupDTO{}, Tasks: []TaskDTO{}}
	rows, err := s.DB.Query(ctx, `SELECT id, name, is_default, created_at FROM task_groups WHERE game_id = $1 ORDER BY is_default DESC, created_at, id`, gameID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id uuid.UUID
		var g GroupDTO
		if err := rows.Scan(&id, &g.Name, &g.IsDefault, &g.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		g.ID = id.String()
		out.Groups = append(out.Groups, g)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	q := `SELECT id, title, group_id, position, max_score, deleted_at, created_at FROM tasks WHERE game_id = $1`
	if !includeDeleted {
		q += ` AND deleted_at IS NULL`
	}
	q += ` ORDER BY position, created_at, id`
	trows, err := s.DB.Query(ctx, q, gameID)
	if err != nil {
		return nil, err
	}
	defer trows.Close()
	for trows.Next() {
		var id, gid uuid.UUID
		var t TaskDTO
		if err := trows.Scan(&id, &t.Title, &gid, &t.Position, &t.MaxScore, &t.DeletedAt, &t.CreatedAt); err != nil {
			return nil, err
		}
		t.ID = id.String()
		t.GroupID = gid.String()
		out.Tasks = append(out.Tasks, t)
	}
	return out, trows.Err()
}

func (s *Service) CreateGroup(ctx context.Context, gameID, userID uuid.UUID, name string) (*GroupDTO, int64, error) {
	if _, err := s.presenterRole(ctx, s.DB, gameID, userID); err != nil {
		return nil, 0, err
	}
	name, err := validateName("name", name, 1, 200)
	if err != nil {
		return nil, 0, err
	}
	groupID := uuid.New()
	now := s.Now()
	var out *GroupDTO
	var rev int64
	err = s.Runtime.Submit(ctx, gameID, func(ctx context.Context, sess *runtime.Session) error {
		group := GroupDTO{ID: groupID.String(), Name: name, IsDefault: false, CreatedAt: now}
		res, err := sess.Execute(ctx, runtime.ExecuteOptions{
			Callback: "on_core_event",
			Args: []any{map[string]any{
				"type": "group.created",
				"data": map[string]any{"group_id": groupID, "group": group, "name": name},
			}},
			Optional: true,
			ActorID:  &userID,
			Commit: func(ctx context.Context, tx pgx.Tx, w *runtime.TxWriter, cur *runtime.GameRow, lr *luaengine.Result) error {
				if _, err := tx.Exec(ctx, `INSERT INTO task_groups (id, game_id, name, is_default, created_at, updated_at) VALUES ($1, $2, $3, false, $4, $4)`,
					groupID, gameID, name, now); err != nil {
					return err
				}
				_, err := w.AddEvent(ctx, "core", "group.created", "presenters", marshalJSON(map[string]any{
					"group_id": groupID, "group": group, "name": name,
				}), &userID)
				return err
			},
		})
		if err != nil {
			return err
		}
		out = &group
		rev = res.Revision
		return nil
	})
	if err != nil {
		return nil, 0, mapError(err)
	}
	return out, rev, nil
}

func (s *Service) RenameGroup(ctx context.Context, gameID, userID, groupID uuid.UUID, name string) (*GroupDTO, error) {
	if _, err := s.presenterRole(ctx, s.DB, gameID, userID); err != nil {
		return nil, err
	}
	name, err := validateName("name", name, 1, 200)
	if err != nil {
		return nil, err
	}
	now := s.Now()
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var finished bool
	var rev int64
	if err := tx.QueryRow(ctx, `SELECT finished, state_revision FROM games WHERE id = $1 FOR UPDATE`, gameID).Scan(&finished, &rev); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, NotFound("game_not_found", "Игра не найдена")
		}
		return nil, err
	}
	if finished {
		return nil, Conflict("game_finished", "Игра завершена, изменения недоступны")
	}
	var g GroupDTO
	var id uuid.UUID
	err = tx.QueryRow(ctx, `UPDATE task_groups SET name = $3, updated_at = $4 WHERE id = $1 AND game_id = $2 RETURNING id, name, is_default, created_at`,
		groupID, gameID, name, now).Scan(&id, &g.Name, &g.IsDefault, &g.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, NotFound("group_not_found", "Группа не найдена")
	}
	if err != nil {
		return nil, err
	}
	g.ID = id.String()
	w, err := runtime.NewTxWriter(ctx, tx, gameID, rev, now)
	if err != nil {
		return nil, err
	}
	if _, err := w.AddEvent(ctx, "core", "group.renamed", "presenters", marshalJSON(map[string]any{
		"group_id": id, "name": name,
	}), &userID); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	if w.HasOutbox {
		s.NotifyOutbox()
	}
	return &g, nil
}

func (s *Service) DeleteGroup(ctx context.Context, gameID, userID, groupID uuid.UUID) (int64, error) {
	if _, err := s.presenterRole(ctx, s.DB, gameID, userID); err != nil {
		return 0, err
	}
	var rev int64
	err := s.Runtime.Submit(ctx, gameID, func(ctx context.Context, sess *runtime.Session) error {
		var g GroupDTO
		var id uuid.UUID
		err := s.DB.QueryRow(ctx, `SELECT id, name, is_default, created_at FROM task_groups WHERE id = $1 AND game_id = $2`, groupID, gameID).
			Scan(&id, &g.Name, &g.IsDefault, &g.CreatedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return NotFound("group_not_found", "Группа не найдена")
		}
		if err != nil {
			return err
		}
		g.ID = id.String()
		if g.IsDefault {
			return BadRequest("default_group", "Нельзя удалить группу по умолчанию")
		}
		var defaultID uuid.UUID
		if err := s.DB.QueryRow(ctx, `SELECT id FROM task_groups WHERE game_id = $1 AND is_default`, gameID).Scan(&defaultID); err != nil {
			return err
		}
		var moved []string
		trows, err := s.DB.Query(ctx, `SELECT id FROM tasks WHERE game_id = $1 AND group_id = $2`, gameID, groupID)
		if err != nil {
			return err
		}
		for trows.Next() {
			var tid uuid.UUID
			if err := trows.Scan(&tid); err != nil {
				trows.Close()
				return err
			}
			moved = append(moved, tid.String())
		}
		trows.Close()
		if err := trows.Err(); err != nil {
			return err
		}
		if moved == nil {
			moved = []string{}
		}
		res, err := sess.Execute(ctx, runtime.ExecuteOptions{
			Callback: "on_core_event",
			Args: []any{map[string]any{
				"type": "group.deleted",
				"data": map[string]any{"group_id": groupID, "group": g, "moved_task_ids": moved, "default_group_id": defaultID},
			}},
			Optional: true,
			ActorID:  &userID,
			Commit: func(ctx context.Context, tx pgx.Tx, w *runtime.TxWriter, cur *runtime.GameRow, lr *luaengine.Result) error {
				if _, err := tx.Exec(ctx, `UPDATE tasks SET group_id = $3, updated_at = now() WHERE game_id = $1 AND group_id = $2`, gameID, groupID, defaultID); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `DELETE FROM task_groups WHERE id = $1 AND game_id = $2`, groupID, gameID); err != nil {
					return err
				}
				_, err := w.AddEvent(ctx, "core", "group.deleted", "presenters", marshalJSON(map[string]any{
					"group_id": groupID, "group": g, "moved_task_ids": moved, "default_group_id": defaultID,
				}), &userID)
				return err
			},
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

func (s *Service) CreateTask(ctx context.Context, gameID, userID uuid.UUID, title string, groupID *uuid.UUID) (*TaskDTO, int64, error) {
	if _, err := s.presenterRole(ctx, s.DB, gameID, userID); err != nil {
		return nil, 0, err
	}
	title, err := validateName("title", title, 1, 300)
	if err != nil {
		return nil, 0, err
	}
	var out *TaskDTO
	var rev int64
	err = s.Runtime.Submit(ctx, gameID, func(ctx context.Context, sess *runtime.Session) error {
		gr, err := runtime.LoadGameRow(ctx, s.DB, gameID)
		if err != nil {
			return err
		}
		if gr.Finished {
			return Conflict("game_finished", "Игра завершена, изменения недоступны")
		}
		var gid uuid.UUID
		var gname string
		if groupID != nil {
			err = s.DB.QueryRow(ctx, `SELECT id, name FROM task_groups WHERE id = $1 AND game_id = $2`, *groupID, gameID).Scan(&gid, &gname)
			if errors.Is(err, pgx.ErrNoRows) {
				return NotFound("group_not_found", "Группа не найдена")
			}
			if err != nil {
				return err
			}
		} else {
			err = s.DB.QueryRow(ctx, `SELECT id, name FROM task_groups WHERE game_id = $1 AND is_default`, gameID).Scan(&gid, &gname)
			if err != nil {
				return err
			}
		}
		var maxPos int
		if err := s.DB.QueryRow(ctx, `SELECT COALESCE(MAX(position), -1) FROM tasks WHERE game_id = $1`, gameID).Scan(&maxPos); err != nil {
			return err
		}
		now := s.Now()
		taskID := uuid.New()
		task := TaskDTO{ID: taskID.String(), Title: title, GroupID: gid.String(), Position: maxPos + 1, CreatedAt: now}
		res, err := sess.Execute(ctx, runtime.ExecuteOptions{
			Callback: "on_core_event",
			Args: []any{map[string]any{
				"type": "task.created",
				"data": map[string]any{"task_id": taskID, "task": task, "group_id": gid, "title": title},
			}},
			Optional: true,
			ActorID:  &userID,
			Commit: func(ctx context.Context, tx pgx.Tx, w *runtime.TxWriter, cur *runtime.GameRow, lr *luaengine.Result) error {
				if _, err := tx.Exec(ctx, `INSERT INTO tasks (id, game_id, group_id, title, position, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6, $6)`,
					taskID, gameID, gid, title, task.Position, now); err != nil {
					return err
				}
				_, err := w.AddEvent(ctx, "core", "task.created", "presenters", marshalJSON(map[string]any{
					"task_id": taskID, "task": task, "group_id": gid, "title": title,
				}), &userID)
				return err
			},
		})
		if err != nil {
			return err
		}
		out = &task
		rev = res.Revision
		return nil
	})
	if err != nil {
		return nil, 0, mapError(err)
	}
	return out, rev, nil
}

func (s *Service) UpdateTask(ctx context.Context, gameID, userID, taskID uuid.UUID, title *string, groupID *uuid.UUID) (*TaskDTO, error) {
	if _, err := s.presenterRole(ctx, s.DB, gameID, userID); err != nil {
		return nil, err
	}
	var newTitle *string
	if title != nil {
		t, err := validateName("title", *title, 1, 300)
		if err != nil {
			return nil, err
		}
		newTitle = &t
	}
	now := s.Now()
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var finished bool
	var rev int64
	if err := tx.QueryRow(ctx, `SELECT finished, state_revision FROM games WHERE id = $1 FOR UPDATE`, gameID).Scan(&finished, &rev); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, NotFound("game_not_found", "Игра не найдена")
		}
		return nil, err
	}
	if finished {
		return nil, Conflict("game_finished", "Игра завершена, изменения недоступны")
	}
	var t TaskDTO
	var id, gid uuid.UUID
	err = tx.QueryRow(ctx, `SELECT id, title, group_id, position, max_score, created_at FROM tasks WHERE id = $1 AND game_id = $2 AND deleted_at IS NULL`, taskID, gameID).
		Scan(&id, &t.Title, &gid, &t.Position, &t.MaxScore, &t.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, NotFound("task_not_found", "Задача не найдена")
	}
	if err != nil {
		return nil, err
	}
	if newTitle != nil {
		t.Title = *newTitle
	}
	if groupID != nil {
		var ok bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM task_groups WHERE id = $1 AND game_id = $2)`, *groupID, gameID).Scan(&ok); err != nil {
			return nil, err
		}
		if !ok {
			return nil, NotFound("group_not_found", "Группа не найдена")
		}
		gid = *groupID
	}
	if _, err := tx.Exec(ctx, `UPDATE tasks SET title = $2, group_id = $3, updated_at = $4 WHERE id = $1`, taskID, t.Title, gid, now); err != nil {
		return nil, err
	}
	t.ID = id.String()
	t.GroupID = gid.String()
	w, err := runtime.NewTxWriter(ctx, tx, gameID, rev, now)
	if err != nil {
		return nil, err
	}
	if _, err := w.AddEvent(ctx, "core", "task.updated", "presenters", marshalJSON(map[string]any{
		"task_id": taskID, "task": t, "group_id": gid, "title": t.Title,
	}), &userID); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	if w.HasOutbox {
		s.NotifyOutbox()
	}
	return &t, nil
}

func (s *Service) DeleteTask(ctx context.Context, gameID, userID, taskID uuid.UUID) (int64, error) {
	if _, err := s.presenterRole(ctx, s.DB, gameID, userID); err != nil {
		return 0, err
	}
	var rev int64
	err := s.Runtime.Submit(ctx, gameID, func(ctx context.Context, sess *runtime.Session) error {
		var t TaskDTO
		var id, gid uuid.UUID
		err := s.DB.QueryRow(ctx, `SELECT id, title, group_id, position, created_at FROM tasks WHERE id = $1 AND game_id = $2 AND deleted_at IS NULL`, taskID, gameID).
			Scan(&id, &t.Title, &gid, &t.Position, &t.CreatedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return NotFound("task_not_found", "Задача не найдена")
		}
		if err != nil {
			return err
		}
		t.ID = id.String()
		t.GroupID = gid.String()
		res, err := sess.Execute(ctx, runtime.ExecuteOptions{
			Callback: "on_core_event",
			Args: []any{map[string]any{
				"type": "task.deleted",
				"data": map[string]any{"task_id": taskID, "task": t, "group_id": gid},
			}},
			Optional: true,
			ActorID:  &userID,
			Commit: func(ctx context.Context, tx pgx.Tx, w *runtime.TxWriter, cur *runtime.GameRow, lr *luaengine.Result) error {
				cmd, err := tx.Exec(ctx, `UPDATE tasks SET deleted_at = now(), updated_at = now() WHERE id = $1 AND game_id = $2 AND deleted_at IS NULL`, taskID, gameID)
				if err != nil {
					return err
				}
				if cmd.RowsAffected() != 1 {
					return Conflict("task_already_deleted", "Задача уже удалена")
				}
				_, err = w.AddEvent(ctx, "core", "task.deleted", "presenters", marshalJSON(map[string]any{
					"task_id": taskID, "task": t, "group_id": gid,
				}), &userID)
				return err
			},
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

// ValidateLockTargets checks that a task (non-deleted) and an active team exist in the game.
func (s *Service) ValidateLockTargets(ctx context.Context, gameID, taskID, teamID uuid.UUID) error {
	var ok bool
	err := s.DB.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM tasks WHERE id = $1 AND game_id = $2 AND deleted_at IS NULL)
		   AND EXISTS(SELECT 1 FROM teams WHERE id = $3 AND game_id = $2 AND active)`,
		taskID, gameID, teamID).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return BadRequest("invalid_lock_target", "Задача или команда не найдены")
	}
	return nil
}
