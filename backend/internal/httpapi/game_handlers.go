package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"mathgames/backend/internal/service"
	"mathgames/backend/internal/storage"
)

// ---- game types & admin ----

func (s *Server) handleGameTypes(w http.ResponseWriter, r *http.Request) {
	types, err := s.Svc.ListActiveGameTypes(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"types": types})
}

func (s *Server) requireAdmin(w http.ResponseWriter, r *http.Request) bool {
	u := s.requireUser(w, r)
	if u == nil {
		return false
	}
	if !u.IsAdmin(s.Cfg.AdminGroup) {
		writeJSON(w, 403, map[string]any{"error": apiError{Code: "admin_required", Message: "Требуются права администратора"}})
		return false
	}
	return true
}

func (s *Server) handleAdminGameTypes(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	types, err := s.Svc.ListAdminGameTypes(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"types": types})
}

func (s *Server) handleAdminUpdateGameType(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	u := s.optionalUser(r)
	var in service.AdminGameTypeInput
	if err := s.decodeJSON(w, r, &in, 16*1024); err != nil {
		s.fail(w, r, err)
		return
	}
	t, err := s.Svc.AdminUpdateGameType(r.Context(), u, r.PathValue("type_id"), in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"type": t})
}

// ---- games ----

func (s *Server) handleListGames(w http.ResponseWriter, r *http.Request) {
	finished := r.URL.Query().Get("finished") == "true" || r.URL.Query().Get("finished") == "1"
	items, err := s.Svc.ListGames(r.Context(), finished)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"games": items})
}

func (s *Server) handleCreateGame(w http.ResponseWriter, r *http.Request) {
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	var in service.CreateGameInput
	if err := s.decodeJSON(w, r, &in, int64(s.Cfg.LuaMaxStateBytes)+64*1024); err != nil {
		s.fail(w, r, err)
		return
	}
	res, err := s.Svc.CreateGame(r.Context(), u, in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 201, res)
}

func (s *Server) handleClassView(w http.ResponseWriter, r *http.Request) {
	gameID, ok := gameIDFromPath(w, r)
	if !ok {
		return
	}
	view, err := s.Svc.GetClassView(r.Context(), gameID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, view)
}

func (s *Server) handlePresenterView(w http.ResponseWriter, r *http.Request) {
	gameID, ok := gameIDFromPath(w, r)
	if !ok {
		return
	}
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	view, err := s.Svc.GetPresenterView(r.Context(), gameID, u.ID, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, view)
}

func (s *Server) handleAccess(w http.ResponseWriter, r *http.Request) {
	gameID, ok := gameIDFromPath(w, r)
	if !ok {
		return
	}
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	res, err := s.Svc.GetAccess(r.Context(), gameID, u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) handleRequestAccess(w http.ResponseWriter, r *http.Request) {
	gameID, ok := gameIDFromPath(w, r)
	if !ok {
		return
	}
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	req, already, err := s.Svc.RequestAccess(r.Context(), gameID, u.ID, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"already_presenter": already, "request": req})
}

func (s *Server) handleFinishGame(w http.ResponseWriter, r *http.Request) {
	gameID, ok := gameIDFromPath(w, r)
	if !ok {
		return
	}
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	rev, err := s.Svc.FinishGame(r.Context(), gameID, u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"finished": true, "revision": rev})
}

func (s *Server) handleDeleteGame(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	gameID, ok := gameIDFromPath(w, r)
	if !ok {
		return
	}
	u := s.optionalUser(r)
	if u == nil {
		writeError(w, r, service.Unauthorized(""))
		return
	}
	if err := s.Svc.DeleteGame(r.Context(), u, gameID); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleRetryRuntime(w http.ResponseWriter, r *http.Request) {
	gameID, ok := gameIDFromPath(w, r)
	if !ok {
		return
	}
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	okRestore, errMsg, err := s.Svc.RetryRuntime(r.Context(), gameID, u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": okRestore, "runtime_error": errMsg})
}

// ---- presenters ----

func (s *Server) handleListPresenters(w http.ResponseWriter, r *http.Request) {
	gameID, ok := gameIDFromPath(w, r)
	if !ok {
		return
	}
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	res, err := s.Svc.ListPresenters(r.Context(), gameID, u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) handleDecideRequest(approve bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		gameID, ok := gameIDFromPath(w, r)
		if !ok {
			return
		}
		rid, ok := idFromValue(w, r, "rid")
		if !ok {
			return
		}
		u := s.requireUser(w, r)
		if u == nil {
			return
		}
		if err := s.Svc.DecideJoinRequest(r.Context(), gameID, rid, u.ID, approve); err != nil {
			s.fail(w, r, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	}
}

func (s *Server) handleRemovePresenter(w http.ResponseWriter, r *http.Request) {
	gameID, ok := gameIDFromPath(w, r)
	if !ok {
		return
	}
	targetID, ok := idFromValue(w, r, "uid")
	if !ok {
		return
	}
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	if err := s.Svc.RemovePresenter(r.Context(), gameID, targetID, u.ID); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// ---- teams, tasks, groups ----

func (s *Server) handleListTeams(w http.ResponseWriter, r *http.Request) {
	gameID, ok := gameIDFromPath(w, r)
	if !ok {
		return
	}
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	teams, err := s.Svc.ListTeams(r.Context(), gameID, u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"teams": teams})
}

func (s *Server) handleSetTeamCount(w http.ResponseWriter, r *http.Request) {
	gameID, ok := gameIDFromPath(w, r)
	if !ok {
		return
	}
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	var in struct {
		Count int `json:"count"`
	}
	if err := s.decodeJSON(w, r, &in, 4096); err != nil {
		s.fail(w, r, err)
		return
	}
	teams, rev, err := s.Svc.SetTeamCount(r.Context(), gameID, u.ID, in.Count)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"teams": teams, "revision": rev})
}

func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	gameID, ok := gameIDFromPath(w, r)
	if !ok {
		return
	}
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	includeDeleted := r.URL.Query().Get("include_deleted") == "true" || r.URL.Query().Get("include_deleted") == "1"
	res, err := s.Svc.ListTasks(r.Context(), gameID, u.ID, includeDeleted)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) handleCreateTask(w http.ResponseWriter, r *http.Request) {
	gameID, ok := gameIDFromPath(w, r)
	if !ok {
		return
	}
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	var in struct {
		Title   string  `json:"title"`
		GroupID *string `json:"group_id"`
	}
	if err := s.decodeJSON(w, r, &in, 16*1024); err != nil {
		s.fail(w, r, err)
		return
	}
	var groupID *uuid.UUID
	if in.GroupID != nil && strings.TrimSpace(*in.GroupID) != "" {
		gid, err := uuid.Parse(*in.GroupID)
		if err != nil {
			s.fail(w, r, service.BadRequest("invalid_group_id", "Некорректная группа"))
			return
		}
		groupID = &gid
	}
	task, rev, err := s.Svc.CreateTask(r.Context(), gameID, u.ID, in.Title, groupID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 201, map[string]any{"task": task, "revision": rev})
}

func (s *Server) handleUpdateTask(w http.ResponseWriter, r *http.Request) {
	gameID, ok := gameIDFromPath(w, r)
	if !ok {
		return
	}
	taskID, ok := idFromValue(w, r, "tid")
	if !ok {
		return
	}
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	var in struct {
		Title   *string `json:"title"`
		GroupID *string `json:"group_id"`
	}
	if err := s.decodeJSON(w, r, &in, 16*1024); err != nil {
		s.fail(w, r, err)
		return
	}
	var groupID *uuid.UUID
	if in.GroupID != nil && strings.TrimSpace(*in.GroupID) != "" {
		gid, err := uuid.Parse(*in.GroupID)
		if err != nil {
			s.fail(w, r, service.BadRequest("invalid_group_id", "Некорректная группа"))
			return
		}
		groupID = &gid
	}
	task, err := s.Svc.UpdateTask(r.Context(), gameID, u.ID, taskID, in.Title, groupID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"task": task})
}

func (s *Server) handleDeleteTask(w http.ResponseWriter, r *http.Request) {
	gameID, ok := gameIDFromPath(w, r)
	if !ok {
		return
	}
	taskID, ok := idFromValue(w, r, "tid")
	if !ok {
		return
	}
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	rev, err := s.Svc.DeleteTask(r.Context(), gameID, u.ID, taskID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "revision": rev})
}

func (s *Server) handleCreateGroup(w http.ResponseWriter, r *http.Request) {
	gameID, ok := gameIDFromPath(w, r)
	if !ok {
		return
	}
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	var in struct {
		Name string `json:"name"`
	}
	if err := s.decodeJSON(w, r, &in, 16*1024); err != nil {
		s.fail(w, r, err)
		return
	}
	group, rev, err := s.Svc.CreateGroup(r.Context(), gameID, u.ID, in.Name)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 201, map[string]any{"group": group, "revision": rev})
}

func (s *Server) handleRenameGroup(w http.ResponseWriter, r *http.Request) {
	gameID, ok := gameIDFromPath(w, r)
	if !ok {
		return
	}
	groupID, ok := idFromValue(w, r, "gid")
	if !ok {
		return
	}
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	var in struct {
		Name string `json:"name"`
	}
	if err := s.decodeJSON(w, r, &in, 16*1024); err != nil {
		s.fail(w, r, err)
		return
	}
	group, err := s.Svc.RenameGroup(r.Context(), gameID, u.ID, groupID, in.Name)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"group": group})
}

func (s *Server) handleDeleteGroup(w http.ResponseWriter, r *http.Request) {
	gameID, ok := gameIDFromPath(w, r)
	if !ok {
		return
	}
	groupID, ok := idFromValue(w, r, "gid")
	if !ok {
		return
	}
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	rev, err := s.Svc.DeleteGroup(r.Context(), gameID, u.ID, groupID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "revision": rev})
}

// ---- attempts, actions, history ----

func (s *Server) handleCreateAttempt(w http.ResponseWriter, r *http.Request) {
	gameID, ok := gameIDFromPath(w, r)
	if !ok {
		return
	}
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	var in service.CreateAttemptInput
	if err := s.decodeJSON(w, r, &in, int64(s.Cfg.LuaMaxActionBytes)+256*1024); err != nil {
		s.fail(w, r, err)
		return
	}
	res, err := s.Svc.CreateAttempt(r.Context(), gameID, u, in, r.Header.Get("Idempotency-Key"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	status := 200
	if res.Created {
		status = 201
	}
	writeJSON(w, status, res)
}

func decodeOptionalJSON(w http.ResponseWriter, r *http.Request, dst any, maxBytes int64) error {
	if maxBytes <= 0 {
		maxBytes = 64 * 1024
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return service.BadRequest("invalid_body", "Не удалось прочитать тело запроса")
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, dst); err != nil {
		return service.BadRequest("invalid_json", "Некорректный JSON")
	}
	return nil
}

func (s *Server) handleCancelAttempt(w http.ResponseWriter, r *http.Request) {
	gameID, ok := gameIDFromPath(w, r)
	if !ok {
		return
	}
	attemptID, ok := idFromValue(w, r, "aid")
	if !ok {
		return
	}
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	var in service.CancelAttemptInput
	if err := decodeOptionalJSON(w, r, &in, int64(s.Cfg.LuaMaxActionBytes)+1024); err != nil {
		s.fail(w, r, err)
		return
	}
	res, err := s.Svc.CancelAttempt(r.Context(), gameID, attemptID, u, in, r.Header.Get("Idempotency-Key"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) handleRunAction(w http.ResponseWriter, r *http.Request) {
	gameID, ok := gameIDFromPath(w, r)
	if !ok {
		return
	}
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	var in service.ActionInput
	if err := s.decodeJSON(w, r, &in, int64(s.Cfg.LuaMaxActionBytes)+256*1024); err != nil {
		s.fail(w, r, err)
		return
	}
	res, err := s.Svc.RunAction(r.Context(), gameID, u, in, r.Header.Get("Idempotency-Key"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, res)
}

func parseTimeParam(v string) *time.Time {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil
	}
	if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
		return &t
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return &t
	}
	return nil
}

func parseOptionalUUID(v string) *uuid.UUID {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil
	}
	id, err := uuid.Parse(v)
	if err != nil {
		return nil
	}
	return &id
}

func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	gameID, ok := gameIDFromPath(w, r)
	if !ok {
		return
	}
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	q := r.URL.Query()
	hq := service.HistoryQuery{
		PresenterID: parseOptionalUUID(q.Get("presenter_id")),
		TeamID:      parseOptionalUUID(q.Get("team_id")),
		TaskID:      parseOptionalUUID(q.Get("task_id")),
		EventType:   strings.TrimSpace(q.Get("event_type")),
		From:        parseTimeParam(q.Get("from")),
		To:          parseTimeParam(q.Get("to")),
	}
	if l, err := strconv.Atoi(q.Get("limit")); err == nil {
		hq.Limit = l
	}
	items, err := s.Svc.History(r.Context(), gameID, u.ID, hq)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

// ---- settings, state ----

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	gameID, ok := gameIDFromPath(w, r)
	if !ok {
		return
	}
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	res, err := s.Svc.GetSettings(r.Context(), gameID, u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, res)
}

func readJSONBody(w http.ResponseWriter, r *http.Request, maxBytes int64) ([]byte, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return nil, service.BadRequest("payload_too_large", "Слишком большой запрос")
		}
		return nil, service.BadRequest("invalid_body", "Не удалось прочитать тело запроса")
	}
	return data, nil
}

func (s *Server) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	gameID, ok := gameIDFromPath(w, r)
	if !ok {
		return
	}
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	data, err := readJSONBody(w, r, int64(s.Cfg.LuaMaxStateBytes)+64*1024)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	settings, rev, err := s.Svc.UpdateSettings(r.Context(), gameID, u.ID, json.RawMessage(data))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"settings": settings, "revision": rev})
}

func (s *Server) handleGetState(w http.ResponseWriter, r *http.Request) {
	gameID, ok := gameIDFromPath(w, r)
	if !ok {
		return
	}
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	res, err := s.Svc.GetState(r.Context(), gameID, u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) handleEditState(w http.ResponseWriter, r *http.Request) {
	gameID, ok := gameIDFromPath(w, r)
	if !ok {
		return
	}
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	var in struct {
		State  json.RawMessage `json:"state"`
		Reason string          `json:"reason"`
	}
	if err := s.decodeJSON(w, r, &in, int64(s.Cfg.LuaMaxStateBytes)+64*1024); err != nil {
		s.fail(w, r, err)
		return
	}
	res, err := s.Svc.EditState(r.Context(), gameID, u.ID, in.State, in.Reason)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, res)
}

// ---- materials & files ----

func (s *Server) handleListMaterials(w http.ResponseWriter, r *http.Request) {
	gameID, ok := gameIDFromPath(w, r)
	if !ok {
		return
	}
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	q := r.URL.Query()
	targetType := q.Get("target_type")
	if targetType == "" {
		targetType = "task"
	}
	var targetID *uuid.UUID
	if raw := strings.TrimSpace(q.Get("target_id")); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			s.fail(w, r, service.BadRequest("invalid_target_id", "Некорректный target_id"))
			return
		}
		targetID = &id
	}
	items, err := s.Svc.ListMaterials(r.Context(), gameID, u.ID, targetType, targetID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"materials": items})
}

func (s *Server) handleCreateMaterial(w http.ResponseWriter, r *http.Request) {
	gameID, ok := gameIDFromPath(w, r)
	if !ok {
		return
	}
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	var in service.MaterialInput
	if err := s.decodeJSON(w, r, &in, s.Cfg.MaxMaterialBodySize+64*1024); err != nil {
		s.fail(w, r, err)
		return
	}
	m, err := s.Svc.CreateMaterial(r.Context(), gameID, u, in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 201, map[string]any{"material": m})
}

func (s *Server) handleUpdateMaterial(w http.ResponseWriter, r *http.Request) {
	gameID, ok := gameIDFromPath(w, r)
	if !ok {
		return
	}
	materialID, ok := idFromValue(w, r, "mid")
	if !ok {
		return
	}
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	var in struct {
		Body string `json:"body"`
	}
	if err := s.decodeJSON(w, r, &in, s.Cfg.MaxMaterialBodySize+64*1024); err != nil {
		s.fail(w, r, err)
		return
	}
	m, err := s.Svc.UpdateMaterial(r.Context(), gameID, materialID, u, in.Body)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"material": m})
}

func (s *Server) handleDeleteMaterial(w http.ResponseWriter, r *http.Request) {
	gameID, ok := gameIDFromPath(w, r)
	if !ok {
		return
	}
	materialID, ok := idFromValue(w, r, "mid")
	if !ok {
		return
	}
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	if err := s.Svc.DeleteMaterial(r.Context(), gameID, materialID, u); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleUploadFiles(w http.ResponseWriter, r *http.Request) {
	gameID, ok := gameIDFromPath(w, r)
	if !ok {
		return
	}
	materialID, ok := idFromValue(w, r, "mid")
	if !ok {
		return
	}
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	maxTotal := s.Cfg.MaxUploadBytes*int64(s.Cfg.MaxUploadFiles) + 2*1024*1024
	r.Body = http.MaxBytesReader(w, r.Body, maxTotal)
	mr, err := r.MultipartReader()
	if err != nil {
		s.fail(w, r, service.BadRequest("invalid_multipart", "Ожидается multipart/form-data с файлами"))
		return
	}
	var uploads []service.UploadedFile
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			var mbe *http.MaxBytesError
			if errors.As(err, &mbe) {
				s.fail(w, r, service.BadRequest("file_too_large", "Слишком большой запрос"))
				return
			}
			s.fail(w, r, service.BadRequest("invalid_multipart", "Некорректный multipart-запрос"))
			return
		}
		if part.FileName() == "" {
			_ = part.Close()
			continue
		}
		if len(uploads) >= s.Cfg.MaxUploadFiles {
			_ = part.Close()
			s.fail(w, r, service.BadRequest("too_many_files", fmt.Sprintf("Не более %d файлов за один запрос", s.Cfg.MaxUploadFiles)))
			return
		}
		data, tooBig, rerr := storage.ReadLimited(part, s.Cfg.MaxUploadBytes)
		_ = part.Close()
		if rerr != nil {
			var mbe *http.MaxBytesError
			if errors.As(rerr, &mbe) {
				tooBig = true
			} else {
				s.fail(w, r, service.BadRequest("upload_failed", "Не удалось прочитать файл"))
				return
			}
		}
		if tooBig {
			s.fail(w, r, service.BadRequest("file_too_large", "Файл превышает допустимый размер"))
			return
		}
		uploads = append(uploads, service.UploadedFile{Filename: part.FileName(), Data: data})
	}
	files, err := s.Svc.AddMaterialFiles(r.Context(), gameID, materialID, u, uploads)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 201, map[string]any{"files": files})
}

func (s *Server) handleDownloadFile(w http.ResponseWriter, r *http.Request) {
	gameID, ok := gameIDFromPath(w, r)
	if !ok {
		return
	}
	fileID, ok := idFromValue(w, r, "fid")
	if !ok {
		return
	}
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	sf, rc, err := s.Svc.OpenFile(r.Context(), gameID, fileID, u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer rc.Close()
	h := w.Header()
	h.Set("Content-Type", sf.ContentType)
	h.Set("Content-Length", strconv.FormatInt(sf.SizeBytes, 10))
	h.Set("Content-Disposition", service.ContentDisposition(sf.OriginalName))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'")
	h.Set("Cache-Control", "private, no-store")
	w.WriteHeader(200)
	_, _ = io.Copy(w, rc)
}

func (s *Server) handleDeleteFile(w http.ResponseWriter, r *http.Request) {
	gameID, ok := gameIDFromPath(w, r)
	if !ok {
		return
	}
	fileID, ok := idFromValue(w, r, "fid")
	if !ok {
		return
	}
	u := s.requireUser(w, r)
	if u == nil {
		return
	}
	if err := s.Svc.DeleteFile(r.Context(), gameID, fileID, u.ID); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
