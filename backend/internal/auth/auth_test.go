package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"mathgames/backend/internal/config"
)

func TestOIDCDiscoveryWithTrailingSlash(t *testing.T) {
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	issuer := server.URL + "/application/o/math-games/"
	mux.HandleFunc("/application/o/math-games/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer":                 issuer,
			"authorization_endpoint": issuer + "authorize",
			"token_endpoint":         issuer + "token",
			"jwks_uri":               issuer + "jwks",
		})
	})

	t.Setenv("DATABASE_URL", "postgres://unused")
	t.Setenv("OIDC_ISSUER", issuer)
	t.Setenv("OIDC_CLIENT_ID", "math-games")
	t.Setenv("OIDC_REDIRECT_URL", "https://games.example.org/api/auth/callback")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := NewService(nil, cfg, nil).ensureOIDC(context.Background()); err != nil {
		t.Fatal(err)
	}
}
