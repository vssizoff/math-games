package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/oauth2"

	"mathgames/backend/internal/config"
)

var (
	ErrOIDCDisabled  = errors.New("oidc is not configured")
	ErrNoSession     = errors.New("no valid session")
	ErrInvalidState  = errors.New("invalid or expired oidc state")
	ErrDevAuthDenied = errors.New("dev auth is disabled")
)

// User is an authenticated platform user.
type User struct {
	ID          uuid.UUID
	Username    string
	DisplayName string
	Email       string
	Groups      []string
}

func (u *User) IsAdmin(adminGroup string) bool {
	if u == nil {
		return false
	}
	for _, g := range u.Groups {
		if g == adminGroup {
			return true
		}
	}
	return false
}

func (u *User) Display() string {
	if u == nil {
		return ""
	}
	if u.DisplayName != "" {
		return u.DisplayName
	}
	return u.Username
}

// Service implements OIDC login, dev login, sessions and user persistence.
type Service struct {
	db     *pgxpool.Pool
	cfg    *config.Config
	logger *slog.Logger

	mu       sync.Mutex
	oauth    *oauth2.Config
	provider *oidc.Provider
	verifier *oidc.IDTokenVerifier
}

func NewService(db *pgxpool.Pool, cfg *config.Config, logger *slog.Logger) *Service {
	return &Service{db: db, cfg: cfg, logger: logger}
}

func (s *Service) ensureOIDC(ctx context.Context) error {
	if !s.cfg.OIDCEnabled() {
		return ErrOIDCDisabled
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.oauth != nil {
		return nil
	}
	dctx, cancel := context.WithTimeout(ctx, s.cfg.OIDCDiscoveryWait)
	defer cancel()
	provider, err := oidc.NewProvider(dctx, s.cfg.OIDCIssuer)
	if err != nil {
		return fmt.Errorf("oidc discovery %s: %w", s.cfg.OIDCIssuer, err)
	}
	s.provider = provider
	s.verifier = provider.Verifier(&oidc.Config{ClientID: s.cfg.OIDCClientID})
	s.oauth = &oauth2.Config{
		ClientID:     s.cfg.OIDCClientID,
		ClientSecret: s.cfg.OIDCClientSecret,
		Endpoint:     provider.Endpoint(),
		RedirectURL:  s.cfg.OIDCRedirectURL,
		Scopes:       s.cfg.OIDCScopes,
	}
	return nil
}

// SafeRedirect validates a post-login redirect target (local absolute path only).
func SafeRedirect(p string) string {
	if p == "" || !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.ContainsAny(p, "\r\n\\") {
		return "/"
	}
	return p
}

// StartLogin creates a one-time state and returns the provider authorization URL.
func (s *Service) StartLogin(ctx context.Context, redirectTo string) (string, error) {
	if err := s.ensureOIDC(ctx); err != nil {
		return "", err
	}
	s.mu.Lock()
	oauthCfg := s.oauth
	s.mu.Unlock()

	state := randomToken(24)
	nonce := randomToken(24)
	verifier := randomToken(48)
	challengeRaw := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(challengeRaw[:])

	if _, err := s.db.Exec(ctx, `DELETE FROM oidc_auth_states WHERE created_at < now() - interval '1 hour'`); err != nil {
		s.logger.Warn("cleanup oidc states failed", "error", err.Error())
	}
	if _, err := s.db.Exec(ctx, `INSERT INTO oidc_auth_states (state, nonce, code_verifier, redirect_to) VALUES ($1, $2, $3, $4)`,
		state, nonce, verifier, SafeRedirect(redirectTo)); err != nil {
		return "", err
	}
	url := oauthCfg.AuthCodeURL(state,
		oauth2.SetAuthURLParam("nonce", nonce),
		oauth2.SetAuthURLParam("code_challenge", challenge),
		oauth2.SetAuthURLParam("code_challenge_method", "S256"),
	)
	return url, nil
}

type oidcClaims struct {
	Sub               string `json:"sub"`
	PreferredUsername string `json:"preferred_username"`
	Username          string `json:"username"`
	Name              string `json:"name"`
	Email             string `json:"email"`
	GroupsRaw         any    `json:"-"`
	raw               map[string]any
}

// HandleCallback validates the OIDC callback, upserts the user and opens a session.
// It returns the redirect target and raw session token.
func (s *Service) HandleCallback(ctx context.Context, code, state string) (redirectTo, token string, user *User, expires time.Time, err error) {
	var nonce, verifier, redirect string
	var createdAt time.Time
	err = s.db.QueryRow(ctx, `
		DELETE FROM oidc_auth_states WHERE state = $1
		RETURNING nonce, code_verifier, redirect_to, created_at`, state).Scan(&nonce, &verifier, &redirect, &createdAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", nil, time.Time{}, ErrInvalidState
	}
	if err != nil {
		return "", "", nil, time.Time{}, err
	}
	if time.Since(createdAt) > 15*time.Minute {
		return "", "", nil, time.Time{}, ErrInvalidState
	}
	if err := s.ensureOIDC(ctx); err != nil {
		return "", "", nil, time.Time{}, err
	}
	s.mu.Lock()
	oauthCfg, verifierSvc := s.oauth, s.verifier
	s.mu.Unlock()

	oauthToken, err := oauthCfg.Exchange(ctx, code, oauth2.SetAuthURLParam("code_verifier", verifier))
	if err != nil {
		return "", "", nil, time.Time{}, fmt.Errorf("token exchange: %w", err)
	}
	rawIDToken, ok := oauthToken.Extra("id_token").(string)
	if !ok || rawIDToken == "" {
		return "", "", nil, time.Time{}, errors.New("id_token missing in token response")
	}
	idToken, err := verifierSvc.Verify(ctx, rawIDToken)
	if err != nil {
		return "", "", nil, time.Time{}, fmt.Errorf("verify id_token: %w", err)
	}
	var claims map[string]any
	if err := idToken.Claims(&claims); err != nil {
		return "", "", nil, time.Time{}, fmt.Errorf("decode id_token claims: %w", err)
	}
	if n, _ := claims["nonce"].(string); n != nonce {
		return "", "", nil, time.Time{}, errors.New("id_token nonce mismatch")
	}
	sub := idToken.Subject
	if sub == "" {
		sub, _ = claims["sub"].(string)
	}
	if sub == "" {
		return "", "", nil, time.Time{}, errors.New("id_token has no subject")
	}
	username := firstNonEmpty(str(claims["preferred_username"]), str(claims["username"]), str(claims["email"]), str(claims["name"]), sub)
	displayName := firstNonEmpty(str(claims["name"]), username)
	email := str(claims["email"])
	groups := extractGroups(claims[s.cfg.OIDCGroupsClaim])

	u, err := s.UpsertUser(ctx, s.cfg.OIDCIssuer, sub, username, displayName, email, groups)
	if err != nil {
		return "", "", nil, time.Time{}, err
	}
	token, expires, err = s.CreateSession(ctx, u.ID)
	if err != nil {
		return "", "", nil, time.Time{}, err
	}
	return SafeRedirect(redirect), token, u, expires, nil
}

// DevLogin creates or reuses a local development user and session.
func (s *Service) DevLogin(ctx context.Context, username, displayName string, admin bool) (*User, string, time.Time, error) {
	if !s.cfg.DevAuth {
		return nil, "", time.Time{}, ErrDevAuthDenied
	}
	username = strings.TrimSpace(username)
	if !devUserRe.MatchString(username) {
		return nil, "", time.Time{}, errors.New("username must be 1-64 chars of letters, digits, '.', '_' or '-'")
	}
	if displayName == "" {
		displayName = username
	}
	groups := []string{"dev"}
	if admin {
		groups = append(groups, s.cfg.AdminGroup)
	}
	u, err := s.UpsertUser(ctx, "dev", username, username, displayName, "", groups)
	if err != nil {
		return nil, "", time.Time{}, err
	}
	token, expires, err := s.CreateSession(ctx, u.ID)
	if err != nil {
		return nil, "", time.Time{}, err
	}
	return u, token, expires, nil
}

var devUserRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

func (s *Service) UpsertUser(ctx context.Context, issuer, subject, username, displayName, email string, groups []string) (*User, error) {
	if groups == nil {
		groups = []string{}
	}
	groupsJSON, _ := json.Marshal(groups)
	var u User
	var groupsRaw []byte
	err := s.db.QueryRow(ctx, `
		INSERT INTO users (id, oidc_issuer, oidc_subject, username, display_name, email, groups)
		VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb)
		ON CONFLICT (oidc_issuer, oidc_subject) DO UPDATE SET
			username = EXCLUDED.username,
			display_name = EXCLUDED.display_name,
			email = EXCLUDED.email,
			groups = EXCLUDED.groups,
			updated_at = now()
		RETURNING id, username, display_name, email, groups`,
		uuid.New(), issuer, subject, username, displayName, email, string(groupsJSON),
	).Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &groupsRaw)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(groupsRaw, &u.Groups)
	if u.Groups == nil {
		u.Groups = []string{}
	}
	return &u, nil
}

// CreateSession stores a hashed session token and returns the raw token.
func (s *Service) CreateSession(ctx context.Context, userID uuid.UUID) (string, time.Time, error) {
	token := randomToken(32)
	expires := time.Now().UTC().Add(s.cfg.SessionTTL)
	if _, err := s.db.Exec(ctx, `INSERT INTO sessions (id, user_id, expires_at) VALUES ($1, $2, $3)`,
		hashToken(token), userID, expires); err != nil {
		return "", time.Time{}, err
	}
	return token, expires, nil
}

// LookupSession resolves a raw session token into a user.
func (s *Service) LookupSession(ctx context.Context, token string) (*User, error) {
	if token == "" {
		return nil, ErrNoSession
	}
	var u User
	var groupsRaw []byte
	err := s.db.QueryRow(ctx, `
		SELECT u.id, u.username, u.display_name, u.email, u.groups
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.id = $1 AND s.expires_at > now()`, hashToken(token)).
		Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &groupsRaw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNoSession
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(groupsRaw, &u.Groups)
	if u.Groups == nil {
		u.Groups = []string{}
	}
	return &u, nil
}

// DeleteSession invalidates a session token.
func (s *Service) DeleteSession(ctx context.Context, token string) {
	if token == "" {
		return
	}
	_, _ = s.db.Exec(ctx, `DELETE FROM sessions WHERE id = $1`, hashToken(token))
}

func hashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

func randomToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func str(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func extractGroups(v any) []string {
	var out []string
	switch x := v.(type) {
	case []any:
		for _, item := range x {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
	case []string:
		out = append(out, x...)
	case string:
		if x != "" {
			out = append(out, x)
		}
	}
	return out
}
