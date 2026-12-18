package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds all runtime configuration loaded from environment variables.
type Config struct {
	AppEnv              string
	HTTPAddr            string
	DatabaseURL         string
	MigrateOnStart      bool
	AutoRestore         bool
	LogLevel            string
	PublicBaseURL       string
	StorageDir          string
	MaxUploadBytes      int64
	MaxUploadFiles      int
	MaxMaterialBodySize int64

	// Auth
	OIDCIssuer         string
	OIDCClientID       string
	OIDCClientSecret   string
	OIDCRedirectURL    string
	OIDCScopes         []string
	OIDCGroupsClaim    string
	AdminGroup         string
	DevAuth            bool
	CookieSecure       bool
	SessionTTL         time.Duration
	SessionCookieName  string
	OIDCDiscoveryWait  time.Duration
	AuthAllowedOrigins []string

	// WebSocket
	WSHeartbeatInterval time.Duration
	WSHeartbeatTimeout  time.Duration

	// Lua limits
	LuaTimeout        time.Duration
	LuaMaxStateBytes  int
	LuaMaxEventBytes  int
	LuaMaxEvents      int
	LuaMaxTimers      int
	LuaMaxActionBytes int
	LuaMaxTimerDelay  time.Duration
}

func Load() (*Config, error) {
	c := &Config{
		AppEnv:              get("APP_ENV", "development"),
		HTTPAddr:            get("HTTP_ADDR", ":8080"),
		DatabaseURL:         get("DATABASE_URL", ""),
		MigrateOnStart:      getBool("MIGRATE_ON_START", true),
		AutoRestore:         getBool("AUTO_RESTORE", true),
		LogLevel:            strings.ToLower(get("LOG_LEVEL", "info")),
		PublicBaseURL:       strings.TrimRight(get("PUBLIC_BASE_URL", ""), "/"),
		StorageDir:          get("STORAGE_DIR", "./data/files"),
		MaxUploadBytes:      int64(getInt("MAX_UPLOAD_BYTES", 10*1024*1024)),
		MaxUploadFiles:      getInt("MAX_UPLOAD_FILES", 5),
		MaxMaterialBodySize: int64(getInt("MAX_MATERIAL_BODY_BYTES", 1024*1024)),

		// OIDC requires an exact issuer match, including a trailing slash.
		OIDCIssuer:        get("OIDC_ISSUER", ""),
		OIDCClientID:      get("OIDC_CLIENT_ID", ""),
		OIDCClientSecret:  get("OIDC_CLIENT_SECRET", ""),
		OIDCRedirectURL:   get("OIDC_REDIRECT_URL", ""),
		OIDCScopes:        splitList(get("OIDC_SCOPES", "openid profile email groups")),
		OIDCGroupsClaim:   get("OIDC_GROUPS_CLAIM", "groups"),
		AdminGroup:        get("ADMIN_GROUP", "admins"),
		DevAuth:           getBool("DEV_AUTH", false),
		CookieSecure:      getBool("COOKIE_SECURE", false),
		SessionTTL:        time.Duration(getInt("SESSION_TTL_HOURS", 336)) * time.Hour,
		SessionCookieName: get("SESSION_COOKIE_NAME", "mg_session"),
		OIDCDiscoveryWait: time.Duration(getInt("OIDC_DISCOVERY_TIMEOUT_SECONDS", 10)) * time.Second,

		WSHeartbeatInterval: time.Duration(getInt("WS_HEARTBEAT_INTERVAL_SECONDS", 15)) * time.Second,
		WSHeartbeatTimeout:  time.Duration(getInt("WS_HEARTBEAT_TIMEOUT_SECONDS", 40)) * time.Second,

		LuaTimeout:        time.Duration(getInt("LUA_TIMEOUT_MS", 2000)) * time.Millisecond,
		LuaMaxStateBytes:  getInt("LUA_MAX_STATE_BYTES", 1024*1024),
		LuaMaxEventBytes:  getInt("LUA_MAX_EVENT_BYTES", 64*1024),
		LuaMaxEvents:      getInt("LUA_MAX_EVENTS", 100),
		LuaMaxTimers:      getInt("LUA_MAX_TIMERS", 100),
		LuaMaxActionBytes: getInt("LUA_MAX_ACTION_BYTES", 64*1024),
		LuaMaxTimerDelay:  time.Duration(getInt("LUA_MAX_TIMER_DELAY_SECONDS", 30*24*3600)) * time.Second,
	}
	if c.DatabaseURL == "" {
		return nil, fmt.Errorf("DATABASE_URL is required")
	}
	if c.OIDCIssuer != "" {
		if c.OIDCClientID == "" || c.OIDCRedirectURL == "" {
			return nil, fmt.Errorf("OIDC_CLIENT_ID and OIDC_REDIRECT_URL are required when OIDC_ISSUER is set")
		}
	}
	if !c.DevAuth && c.OIDCIssuer == "" {
		return nil, fmt.Errorf("either OIDC_ISSUER or DEV_AUTH=true must be configured")
	}
	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		return nil, fmt.Errorf("invalid LOG_LEVEL %q", c.LogLevel)
	}
	if c.LuaTimeout <= 0 {
		return nil, fmt.Errorf("LUA_TIMEOUT_MS must be positive")
	}
	return c, nil
}

func (c *Config) OIDCEnabled() bool { return c.OIDCIssuer != "" }

func get(key, def string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return def
}

func getInt(key string, def int) int {
	if v, ok := os.LookupEnv(key); ok && strings.TrimSpace(v) != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return n
		}
	}
	return def
}

func getBool(key string, def bool) bool {
	if v, ok := os.LookupEnv(key); ok && strings.TrimSpace(v) != "" {
		if b, err := strconv.ParseBool(strings.TrimSpace(v)); err == nil {
			return b
		}
	}
	return def
}

func splitList(s string) []string {
	var out []string
	for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' }) {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}
