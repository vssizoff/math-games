package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"runtime/debug"
	"strings"
	"time"

	"github.com/google/uuid"

	"mathgames/backend/internal/auth"
	"mathgames/backend/internal/config"
	"mathgames/backend/internal/service"
)

// Server exposes the HTTP API and WebSocket endpoint.
type Server struct {
	Svc    *service.Service
	Auth   *auth.Service
	Cfg    *config.Config
	Logger *slog.Logger
	mux    *http.ServeMux
}

func NewServer(svc *service.Service, authSvc *auth.Service, cfg *config.Config, logger *slog.Logger) *Server {
	s := &Server{Svc: svc, Auth: authSvc, Cfg: cfg, Logger: logger}
	s.routes()
	return s
}

func (s *Server) routes() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /api/auth/me", s.handleMe)
	mux.HandleFunc("GET /api/auth/login", s.handleLogin)
	mux.HandleFunc("GET /api/auth/callback", s.handleCallback)
	mux.HandleFunc("POST /api/auth/logout", s.handleLogout)
	mux.HandleFunc("POST /api/auth/dev-login", s.handleDevLogin)

	mux.HandleFunc("GET /api/game-types", s.handleGameTypes)

	mux.HandleFunc("GET /api/admin/game-types", s.handleAdminGameTypes)
	mux.HandleFunc("PUT /api/admin/game-types/{type_id}", s.handleAdminUpdateGameType)

	mux.HandleFunc("GET /api/games", s.handleListGames)
	mux.HandleFunc("POST /api/games", s.handleCreateGame)
	mux.HandleFunc("GET /api/games/{id}/class-view", s.handleClassView)
	mux.HandleFunc("GET /api/games/{id}/presenter-view", s.handlePresenterView)
	mux.HandleFunc("GET /api/games/{id}/access", s.handleAccess)
	mux.HandleFunc("POST /api/games/{id}/access/request", s.handleRequestAccess)
	mux.HandleFunc("POST /api/games/{id}/finish", s.handleFinishGame)
	mux.HandleFunc("DELETE /api/games/{id}", s.handleDeleteGame)
	mux.HandleFunc("POST /api/games/{id}/runtime/retry", s.handleRetryRuntime)

	mux.HandleFunc("GET /api/games/{id}/presenters", s.handleListPresenters)
	mux.HandleFunc("POST /api/games/{id}/presenters/requests/{rid}/approve", s.handleDecideRequest(true))
	mux.HandleFunc("POST /api/games/{id}/presenters/requests/{rid}/reject", s.handleDecideRequest(false))
	mux.HandleFunc("DELETE /api/games/{id}/presenters/{uid}", s.handleRemovePresenter)

	mux.HandleFunc("GET /api/games/{id}/teams", s.handleListTeams)
	mux.HandleFunc("PUT /api/games/{id}/teams/count", s.handleSetTeamCount)

	mux.HandleFunc("GET /api/games/{id}/tasks", s.handleListTasks)
	mux.HandleFunc("POST /api/games/{id}/tasks", s.handleCreateTask)
	mux.HandleFunc("PATCH /api/games/{id}/tasks/{tid}", s.handleUpdateTask)
	mux.HandleFunc("DELETE /api/games/{id}/tasks/{tid}", s.handleDeleteTask)
	mux.HandleFunc("POST /api/games/{id}/groups", s.handleCreateGroup)
	mux.HandleFunc("PATCH /api/games/{id}/groups/{gid}", s.handleRenameGroup)
	mux.HandleFunc("DELETE /api/games/{id}/groups/{gid}", s.handleDeleteGroup)

	mux.HandleFunc("POST /api/games/{id}/attempts", s.handleCreateAttempt)
	mux.HandleFunc("POST /api/games/{id}/attempts/{aid}/cancel", s.handleCancelAttempt)
	mux.HandleFunc("POST /api/games/{id}/actions", s.handleRunAction)
	mux.HandleFunc("GET /api/games/{id}/history", s.handleHistory)

	mux.HandleFunc("GET /api/games/{id}/settings", s.handleGetSettings)
	mux.HandleFunc("PUT /api/games/{id}/settings", s.handleUpdateSettings)
	mux.HandleFunc("GET /api/games/{id}/state", s.handleGetState)
	mux.HandleFunc("PUT /api/games/{id}/state", s.handleEditState)

	mux.HandleFunc("GET /api/games/{id}/materials", s.handleListMaterials)
	mux.HandleFunc("POST /api/games/{id}/materials", s.handleCreateMaterial)
	mux.HandleFunc("PUT /api/games/{id}/materials/{mid}", s.handleUpdateMaterial)
	mux.HandleFunc("DELETE /api/games/{id}/materials/{mid}", s.handleDeleteMaterial)
	mux.HandleFunc("POST /api/games/{id}/materials/{mid}/files", s.handleUploadFiles)
	mux.HandleFunc("GET /api/games/{id}/files/{fid}", s.handleDownloadFile)
	mux.HandleFunc("DELETE /api/games/{id}/files/{fid}", s.handleDeleteFile)

	mux.HandleFunc("GET /api/ws", s.handleWS)

	s.mux = mux
}

// Handler returns the root handler with middleware applied.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		defer func() {
			if rec := recover(); rec != nil {
				s.Logger.Error("http panic", "method", r.Method, "path", r.URL.Path, "panic", rec, "stack", string(debug.Stack()))
				writeError(w, r, &service.AppError{Status: 500, Code: "internal_error", Message: "Внутренняя ошибка сервера"})
			}
		}()
		if strings.HasPrefix(r.URL.Path, "/api/") {
			if !s.checkOrigin(r) {
				writeError(w, r, service.Forbidden("invalid_origin", "Недопустимый Origin запроса"))
				return
			}
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Referrer-Policy", "same-origin")
		}
		sw := &statusWriter{ResponseWriter: w, status: 200}
		s.mux.ServeHTTP(sw, r)
		if r.URL.Path != "/api/health" {
			s.Logger.Debug("http request", "method", r.Method, "path", r.URL.Path, "status", sw.status, "duration_ms", time.Since(start).Milliseconds())
		}
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Flush allows WebSocket hijacking/response controller flushing through wrappers.
func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *Server) checkOrigin(r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
		return true
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	for _, allowed := range s.Cfg.AuthAllowedOrigins {
		if strings.EqualFold(strings.TrimRight(origin, "/"), strings.TrimRight(allowed, "/")) {
			return true
		}
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.Svc.DB.Ping(ctx); err != nil {
		writeJSON(w, 503, map[string]any{"status": "error", "database": "down", "time": time.Now().UTC()})
		return
	}
	writeJSON(w, 200, map[string]any{"status": "ok", "database": "ok", "time": time.Now().UTC()})
}

// ---- JSON & error helpers ----

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if v == nil {
		return
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func writeError(w http.ResponseWriter, r *http.Request, err error) {
	var app *service.AppError
	if errors.As(err, &app) {
		writeJSON(w, app.Status, map[string]any{"error": apiError{Code: app.Code, Message: app.Message, Details: app.Details}})
		return
	}
	// Fallback: never leak internals.
	writeJSON(w, 500, map[string]any{"error": apiError{Code: "internal_error", Message: "Внутренняя ошибка сервера"}})
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	app := service.MapError(err)
	var a *service.AppError
	if errors.As(app, &a) {
		if a.Status >= 500 {
			s.Logger.Error("api error", "method", r.Method, "path", r.URL.Path, "code", a.Code, "error", err.Error())
		}
		writeJSON(w, a.Status, map[string]any{"error": apiError{Code: a.Code, Message: a.Message, Details: a.Details}})
		return
	}
	s.Logger.Error("api internal error", "method", r.Method, "path", r.URL.Path, "error", err.Error())
	writeJSON(w, 500, map[string]any{"error": apiError{Code: "internal_error", Message: "Внутренняя ошибка сервера"}})
}

func (s *Server) decodeJSON(w http.ResponseWriter, r *http.Request, dst any, maxBytes int64) error {
	if maxBytes <= 0 {
		maxBytes = 2 * 1024 * 1024
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return service.BadRequest("payload_too_large", "Слишком большой запрос")
		}
		if errors.Is(err, io.EOF) {
			return service.BadRequest("invalid_json", "Ожидается JSON-тело запроса")
		}
		return service.BadRequest("invalid_json", "Некорректный JSON")
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return service.BadRequest("invalid_json", "Некорректный JSON")
	}
	return nil
}

// ---- auth helpers ----

func (s *Server) sessionToken(r *http.Request) string {
	c, err := r.Cookie(s.Cfg.SessionCookieName)
	if err != nil {
		return ""
	}
	return c.Value
}

func (s *Server) optionalUser(r *http.Request) *auth.User {
	token := s.sessionToken(r)
	if token == "" {
		return nil
	}
	u, err := s.Auth.LookupSession(r.Context(), token)
	if err != nil {
		return nil
	}
	return u
}

// requireUser returns the authenticated user or writes a 401 and returns nil.
func (s *Server) requireUser(w http.ResponseWriter, r *http.Request) *auth.User {
	u := s.optionalUser(r)
	if u == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": apiError{Code: "unauthorized", Message: "Требуется авторизация"}})
		return nil
	}
	return u
}

func (s *Server) setSessionCookie(w http.ResponseWriter, token string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     s.Cfg.SessionCookieName,
		Value:    token,
		Path:     "/",
		Expires:  expires,
		MaxAge:   int(time.Until(expires).Seconds()),
		HttpOnly: true,
		Secure:   s.Cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     s.Cfg.SessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   s.Cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

func gameIDFromPath(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	raw := r.PathValue("id")
	id, err := uuid.Parse(raw)
	if err != nil {
		writeError(w, r, service.BadRequest("invalid_id", "Некорректный идентификатор игры"))
		return uuid.Nil, false
	}
	return id, true
}

func idFromValue(w http.ResponseWriter, r *http.Request, name string) (uuid.UUID, bool) {
	id, err := uuid.Parse(r.PathValue(name))
	if err != nil {
		writeError(w, r, service.BadRequest("invalid_id", "Некорректный идентификатор"))
		return uuid.Nil, false
	}
	return id, true
}

func requestID(r *http.Request) string { return r.Header.Get("X-Request-ID") }
