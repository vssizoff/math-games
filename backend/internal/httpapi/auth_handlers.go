package httpapi

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"mathgames/backend/internal/auth"
	"mathgames/backend/internal/service"
)

type meResponse struct {
	Authenticated bool       `json:"authenticated"`
	User          *meUser    `json:"user,omitempty"`
	DevAuth       bool       `json:"dev_auth"`
	OIDCEnabled   bool       `json:"oidc_enabled"`
	IsAdmin       bool       `json:"is_admin"`
	AdminGroup    string     `json:"admin_group"`
	ServerTime    time.Time  `json:"server_time"`
	ExpiresAt     *time.Time `json:"-"`
}

type meUser struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email,omitempty"`
	IsAdmin     bool   `json:"is_admin"`
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	resp := meResponse{DevAuth: s.Cfg.DevAuth, OIDCEnabled: s.Cfg.OIDCEnabled(), AdminGroup: s.Cfg.AdminGroup, ServerTime: time.Now().UTC()}
	if u := s.optionalUser(r); u != nil {
		resp.Authenticated = true
		resp.IsAdmin = u.IsAdmin(s.Cfg.AdminGroup)
		resp.User = &meUser{ID: u.ID.String(), Username: u.Username, DisplayName: u.Display(), Email: u.Email, IsAdmin: resp.IsAdmin}
	}
	writeJSON(w, 200, resp)
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	redirect := auth.SafeRedirect(r.URL.Query().Get("redirect"))
	url, err := s.Auth.StartLogin(r.Context(), redirect)
	if err != nil {
		if errors.Is(err, auth.ErrOIDCDisabled) {
			writeJSON(w, 503, map[string]any{"error": apiError{Code: "oidc_disabled", Message: "OIDC не настроен"}})
			return
		}
		s.Logger.Error("start oidc login failed", "error", err.Error())
		writeJSON(w, 502, map[string]any{"error": apiError{Code: "oidc_unavailable", Message: "Не удалось обратиться к OIDC-провайдеру"}})
		return
	}
	http.Redirect(w, r, url, http.StatusFound)
}

func (s *Server) handleCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if e := q.Get("error"); e != "" {
		writeJSON(w, 400, map[string]any{"error": apiError{Code: "oidc_denied", Message: "OIDC-провайдер отклонил вход: " + e}})
		return
	}
	code, state := q.Get("code"), q.Get("state")
	if code == "" || state == "" {
		writeJSON(w, 400, map[string]any{"error": apiError{Code: "invalid_callback", Message: "Некорректный OIDC callback"}})
		return
	}
	redirect, token, _, expires, err := s.Auth.HandleCallback(r.Context(), code, state)
	if err != nil {
		if errors.Is(err, auth.ErrInvalidState) {
			writeJSON(w, 400, map[string]any{"error": apiError{Code: "invalid_state", Message: "Сессия входа истекла или недействительна. Повторите вход."}})
			return
		}
		s.Logger.Error("oidc callback failed", "error", err.Error())
		writeJSON(w, 502, map[string]any{"error": apiError{Code: "oidc_error", Message: "Не удалось завершить вход через OIDC"}})
		return
	}
	s.setSessionCookie(w, token, expires)
	http.Redirect(w, r, redirect, http.StatusFound)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	token := s.sessionToken(r)
	s.Auth.DeleteSession(r.Context(), token)
	s.clearSessionCookie(w)
	writeJSON(w, 200, map[string]any{"ok": true})
}

type devLoginInput struct {
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Admin       bool   `json:"admin"`
}

func (s *Server) handleDevLogin(w http.ResponseWriter, r *http.Request) {
	if !s.Cfg.DevAuth {
		writeJSON(w, 403, map[string]any{"error": apiError{Code: "dev_auth_disabled", Message: "DEV_AUTH выключен"}})
		return
	}
	var in devLoginInput
	if err := s.decodeJSON(w, r, &in, 16*1024); err != nil {
		s.fail(w, r, err)
		return
	}
	if strings.TrimSpace(in.DisplayName) == "" {
		in.DisplayName = in.Username
	}
	if len([]rune(in.DisplayName)) > 100 {
		writeJSON(w, 400, map[string]any{"error": apiError{Code: "invalid_display_name", Message: "Слишком длинное отображаемое имя"}})
		return
	}
	u, token, expires, err := s.Auth.DevLogin(r.Context(), in.Username, in.DisplayName, in.Admin)
	if err != nil {
		if errors.Is(err, auth.ErrDevAuthDenied) {
			writeJSON(w, 403, map[string]any{"error": apiError{Code: "dev_auth_disabled", Message: "DEV_AUTH выключен"}})
			return
		}
		if strings.Contains(err.Error(), "username must be") {
			writeJSON(w, 400, map[string]any{"error": apiError{Code: "invalid_username", Message: "Имя пользователя: 1-64 символа (буквы, цифры, '.', '_', '-')"}})
			return
		}
		s.fail(w, r, err)
		return
	}
	s.setSessionCookie(w, token, expires)
	isAdmin := u.IsAdmin(s.Cfg.AdminGroup)
	writeJSON(w, 200, map[string]any{
		"authenticated": true,
		"is_admin":      isAdmin,
		"user":          meUser{ID: u.ID.String(), Username: u.Username, DisplayName: u.Display(), Email: u.Email, IsAdmin: isAdmin},
	})
}

var _ = service.BadRequest
