package httpapi_test

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"math/big"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"mathgames/backend/internal/auth"
	"mathgames/backend/internal/config"
	"mathgames/backend/internal/db"
	"mathgames/backend/internal/gametypes"
	"mathgames/backend/internal/httpapi"
	"mathgames/backend/internal/runtime"
	"mathgames/backend/internal/service"
	"mathgames/backend/internal/storage"
)

const probeGameLua = `
local game = {}
function game.on_create(ctx, settings)
  ctx.state.set({ created = true })
end
function game.on_restore(ctx)
end
function game.on_action(ctx, action)
  ctx.emit("probe.internal", { secret = "internal-only" }, "internal")
  ctx.emit("probe.presenters", { note = "presenters-only" }, "presenters")
  ctx.emit("probe.public", { note = "public-only" }, "public")
  ctx.state.set({ last = action.type })
  return { ok = true }
end
function game.get_class_view(ctx)
  return { kind = "class", state = ctx.state.get() }
end
function game.get_presenter_view(ctx)
  return { kind = "presenter", state = ctx.state.get() }
end
return game
`

func probeGameType() *gametypes.Type {
	allowFailed := true
	return &gametypes.Type{
		Manifest: gametypes.Manifest{
			ID:      "probe-game",
			Name:    "Probe game",
			Version: "1.0.0",
			Logic:   gametypes.ManifestLogic{Runtime: "lua-5.1", Entrypoint: "logic/main.lua"},
			Scoring: gametypes.ManifestScoring{Interface: "custom", AllowFailed: &allowFailed, DefaultTeamCount: 2, QuickScores: []float64{1}},
		},
		FS: fstest.MapFS{"logic/main.lua": &fstest.MapFile{Data: []byte(probeGameLua)}},
	}
}

type testStack struct {
	t       *testing.T
	cfg     *config.Config
	pool    *pgxpool.Pool
	svc     *service.Service
	authSvc *auth.Service
	api     *httpapi.Server
	httpSrv *http.Server
	baseURL string
	storage string
	cancel  context.CancelFunc
	closed  bool
}

func newStack(t *testing.T, mutate ...func(*config.Config)) *testStack {
	t.Helper()
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL is not set; skipping integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	pool, err := db.Connect(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect test db: %v", err)
	}
	if _, err := pool.Exec(ctx, `DROP SCHEMA public CASCADE`); err != nil {
		t.Fatalf("drop schema: %v", err)
	}
	if _, err := pool.Exec(ctx, `CREATE SCHEMA public`); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	cfg := &config.Config{
		AppEnv:              "test",
		HTTPAddr:            "",
		DatabaseURL:         dbURL,
		MigrateOnStart:      false,
		AutoRestore:         false,
		LogLevel:            "error",
		StorageDir:          t.TempDir(),
		MaxUploadBytes:      2 * 1024 * 1024,
		MaxUploadFiles:      5,
		MaxMaterialBodySize: 1024 * 1024,
		OIDCScopes:          []string{"openid", "profile", "email", "groups"},
		OIDCGroupsClaim:     "groups",
		AdminGroup:          "admins",
		DevAuth:             true,
		SessionTTL:          24 * time.Hour,
		SessionCookieName:   "mg_session",
		OIDCDiscoveryWait:   5 * time.Second,
		WSHeartbeatInterval: 200 * time.Millisecond,
		WSHeartbeatTimeout:  900 * time.Millisecond,
		LuaTimeout:          2 * time.Second,
		LuaMaxStateBytes:    1024 * 1024,
		LuaMaxEventBytes:    64 * 1024,
		LuaMaxEvents:        100,
		LuaMaxTimers:        100,
		LuaMaxActionBytes:   64 * 1024,
		LuaMaxTimerDelay:    30 * 24 * time.Hour,
	}
	for _, fn := range mutate {
		fn(cfg)
	}

	embedded, err := gametypes.LoadEmbedded()
	if err != nil {
		t.Fatalf("load embedded types: %v", err)
	}
	all := append(embedded.List(), probeGameType())
	reg := gametypes.NewRegistryFromTypes(all...)

	files, err := storage.New(cfg.StorageDir)
	if err != nil {
		t.Fatalf("storage: %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := service.New(pool, cfg, reg, files, logger)
	svc.InitRuntime()
	authSvc := auth.NewService(pool, cfg, logger)
	api := httpapi.NewServer(svc, authSvc, cfg, logger)

	outCtx, outCancel := context.WithCancel(context.Background())
	go svc.RunOutbox(outCtx)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listener: %v", err)
	}
	httpSrv := &http.Server{Handler: api.Handler()}
	go func() { _ = httpSrv.Serve(ln) }()

	ts := &testStack{
		t: t, cfg: cfg, pool: pool, svc: svc, authSvc: authSvc, api: api, httpSrv: httpSrv,
		baseURL: "http://" + ln.Addr().String(), storage: cfg.StorageDir, cancel: outCancel,
	}
	t.Cleanup(ts.close)
	// Wait for server to accept connections.
	deadline := time.Now().Add(3 * time.Second)
	for {
		resp, err := http.Get(ts.baseURL + "/api/health")
		if err == nil {
			_ = resp.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("server did not start: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	return ts
}

func (ts *testStack) close() {
	if ts.closed {
		return
	}
	ts.closed = true
	ts.cancel()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = ts.httpSrv.Shutdown(ctx)
	ts.svc.Runtime.Shutdown()
	ts.pool.Close()
}

type apiResp struct {
	Status int
	Header http.Header
	Raw    []byte
	Body   map[string]any
}

func (r *apiResp) errCode() string {
	if r.Body == nil {
		return ""
	}
	e, _ := r.Body["error"].(map[string]any)
	if e == nil {
		return ""
	}
	s, _ := e["code"].(string)
	return s
}

func newHTTPClient(t *testing.T) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Jar: jar, Timeout: 15 * time.Second}
}

func (ts *testStack) request(c *http.Client, method, path string, body any, headers ...string) *apiResp {
	ts.t.Helper()
	var rdr io.Reader
	contentType := ""
	switch v := body.(type) {
	case nil:
	case []byte:
		rdr = bytes.NewReader(v)
	case string:
		rdr = strings.NewReader(v)
		contentType = "application/json"
	default:
		b, err := json.Marshal(v)
		if err != nil {
			ts.t.Fatalf("marshal body: %v", err)
		}
		rdr = bytes.NewReader(b)
		contentType = "application/json"
	}
	req, err := http.NewRequest(method, ts.baseURL+path, rdr)
	if err != nil {
		ts.t.Fatalf("new request: %v", err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := c.Do(req)
	if err != nil {
		ts.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		ts.t.Fatalf("read response: %v", err)
	}
	out := &apiResp{Status: resp.StatusCode, Header: resp.Header, Raw: raw}
	var decoded map[string]any
	if len(raw) > 0 && json.Unmarshal(raw, &decoded) == nil {
		out.Body = decoded
	}
	return out
}

func (ts *testStack) devLogin(username string, admin bool) (*http.Client, string) {
	ts.t.Helper()
	c := newHTTPClient(ts.t)
	resp := ts.request(c, "POST", "/api/auth/dev-login", map[string]any{"username": username, "admin": admin, "display_name": strings.Title(username)})
	if resp.Status != 200 {
		ts.t.Fatalf("dev login %s failed: %d %s", username, resp.Status, string(resp.Raw))
	}
	user := resp.Body["user"].(map[string]any)
	return c, user["id"].(string)
}

func expectStatus(t *testing.T, r *apiResp, want int, what string) {
	t.Helper()
	if r.Status != want {
		t.Fatalf("%s: status %d, want %d; body=%s", what, r.Status, want, string(r.Raw))
	}
}

func expectError(t *testing.T, r *apiResp, status int, code, what string) {
	t.Helper()
	if r.Status != status {
		t.Fatalf("%s: status %d, want %d; body=%s", what, r.Status, status, string(r.Raw))
	}
	if code != "" && r.errCode() != code {
		t.Fatalf("%s: error code %q, want %q; body=%s", what, r.errCode(), code, string(r.Raw))
	}
}

func (ts *testStack) activateType(admin *http.Client, typeID, mode string, active bool) {
	ts.t.Helper()
	resp := ts.request(admin, "PUT", "/api/admin/game-types/"+typeID, map[string]any{"scoring_mode": mode, "active": active})
	expectStatus(ts.t, resp, 200, "activate type "+typeID)
}

func (ts *testStack) createGame(c *http.Client, name, typeID string, teamCount int, settings map[string]any) (string, map[string]any) {
	ts.t.Helper()
	if settings == nil {
		settings = map[string]any{}
	}
	resp := ts.request(c, "POST", "/api/games", map[string]any{
		"name": name, "type_id": typeID, "team_count": teamCount, "settings": settings,
	})
	expectStatus(ts.t, resp, 201, "create game "+name)
	g := resp.Body["game"].(map[string]any)
	return g["id"].(string), resp.Body
}

func (ts *testStack) addTask(c *http.Client, gameID, title string, groupID string) map[string]any {
	ts.t.Helper()
	body := map[string]any{"title": title}
	if groupID != "" {
		body["group_id"] = groupID
	}
	resp := ts.request(c, "POST", "/api/games/"+gameID+"/tasks", body)
	expectStatus(ts.t, resp, 201, "create task")
	return resp.Body["task"].(map[string]any)
}

func (ts *testStack) classView(gameID string) map[string]any {
	ts.t.Helper()
	resp := ts.request(newHTTPClient(ts.t), "GET", "/api/games/"+gameID+"/class-view", nil)
	expectStatus(ts.t, resp, 200, "class view")
	return resp.Body
}

func makePNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, G: 0, B: 0, A: 255})
	img.Set(1, 1, color.RGBA{R: 0, G: 0, B: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func (ts *testStack) uploadFiles(c *http.Client, gameID, materialID string, files map[string][]byte) *apiResp {
	ts.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for name, data := range files {
		fw, err := mw.CreateFormFile("files", name)
		if err != nil {
			ts.t.Fatal(err)
		}
		if _, err := fw.Write(data); err != nil {
			ts.t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		ts.t.Fatal(err)
	}
	return ts.request(c, "POST", "/api/games/"+gameID+"/materials/"+materialID+"/files", buf.Bytes(), "Content-Type", mw.FormDataContentType())
}

// ---------- Tests ----------

func TestEndToEndCoreFlow(t *testing.T) {
	ts := newStack(t)
	anon := newHTTPClient(t)

	// Health
	h := ts.request(anon, "GET", "/api/health", nil)
	expectStatus(t, h, 200, "health")
	if h.Body["database"] != "ok" {
		t.Fatalf("health body: %v", h.Body)
	}

	// Anonymous cannot create a game.
	expectError(t, ts.request(anon, "POST", "/api/games", map[string]any{"name": "x", "type_id": "example-game", "team_count": 2, "settings": map[string]any{}}), 401, "unauthorized", "anon create game")

	admin, _ := ts.devLogin("admin", true)
	alice, aliceID := ts.devLogin("alice", false)
	bob, bobID := ts.devLogin("bob", false)
	carol, _ := ts.devLogin("carol", false)

	// Initially no active game types.
	resp := ts.request(anon, "GET", "/api/game-types", nil)
	expectStatus(t, resp, 200, "public game types")
	if n := len(resp.Body["types"].([]any)); n != 0 {
		t.Fatalf("expected 0 active types, got %d", n)
	}

	// Admin lists installed types; non-admin forbidden.
	expectError(t, ts.request(alice, "GET", "/api/admin/game-types", nil), 403, "admin_required", "non-admin list types")
	resp = ts.request(admin, "GET", "/api/admin/game-types", nil)
	expectStatus(t, resp, 200, "admin list types")
	adminTypes := resp.Body["types"].([]any)
	if len(adminTypes) != 3 {
		t.Fatalf("expected 3 installed types (example-game + regatta + probe-game), got %d: %s", len(adminTypes), string(resp.Raw))
	}
	foundExample := false
	for _, item := range adminTypes {
		m := item.(map[string]any)
		if m["type_id"] == "example-game" {
			foundExample = true
			if m["installed"] != true || m["registered"] != false {
				t.Fatalf("unexpected admin type entry: %v", m)
			}
		}
	}
	if !foundExample {
		t.Fatal("example-game not listed in admin types")
	}
	expectError(t, ts.request(alice, "PUT", "/api/admin/game-types/example-game", map[string]any{"active": true}), 403, "admin_required", "non-admin update type")
	expectError(t, ts.request(admin, "PUT", "/api/admin/game-types/example-game", map[string]any{"scoring_mode": "weird"}), 400, "invalid_scoring_mode", "bad scoring mode")
	ts.activateType(admin, "example-game", "universal", true)
	ts.activateType(admin, "probe-game", "custom", true)

	resp = ts.request(anon, "GET", "/api/game-types", nil)
	expectStatus(t, resp, 200, "public game types after activation")
	if n := len(resp.Body["types"].([]any)); n != 2 {
		t.Fatalf("expected 2 active types, got %d", n)
	}

	// Create game as alice.
	gameID, created := ts.createGame(alice, "Разминка", "example-game", 3, map[string]any{"rounds": 2, "round_duration": 2, "penalty": 5})
	if created["class_url"] != "/game/"+gameID+"/class" || created["presenter_url"] != "/game/"+gameID+"/host" {
		t.Fatalf("unexpected links: class=%v presenter=%v", created["class_url"], created["presenter_url"])
	}
	classURL := "/api/games/" + gameID + "/class-view"
	// Class view is anonymous and does not expose internal fields.
	cv := ts.classView(gameID)
	cvRaw := string(ts.request(anon, "GET", classURL, nil).Raw)
	for _, forbidden := range []string{"plugin_state", "pluginState", "materials", "runtime_error", "settings"} {
		if strings.Contains(cvRaw, forbidden) {
			t.Fatalf("class view leaks forbidden field %q: %s", forbidden, cvRaw)
		}
	}
	cvGame := cv["game"].(map[string]any)
	if cvGame["finished"] != false || cvGame["team_count"].(float64) != 3 {
		t.Fatalf("unexpected class game: %v", cvGame)
	}
	cvLua := cv["lua_view"].(map[string]any)
	if cvLua["phase"] != "idle" || cvLua["rounds_total"].(float64) != 2 || len(cvLua["scores"].([]any)) != 3 {
		t.Fatalf("unexpected lua class view: %v", cvLua)
	}

	// Anonymous/stranger access to presenter-only endpoints.
	expectError(t, ts.request(anon, "GET", "/api/games/"+gameID+"/presenter-view", nil), 401, "unauthorized", "anon presenter view")
	expectError(t, ts.request(anon, "GET", "/api/games/"+gameID+"/materials?target_type=game", nil), 401, "unauthorized", "anon materials")
	expectError(t, ts.request(anon, "GET", "/api/games/"+gameID+"/state", nil), 401, "unauthorized", "anon state")
	expectError(t, ts.request(carol, "GET", "/api/games/"+gameID+"/presenter-view", nil), 403, "not_presenter", "carol presenter view")

	// Creator sees presenter view.
	resp = ts.request(alice, "GET", "/api/games/"+gameID+"/presenter-view", nil)
	expectStatus(t, resp, 200, "creator presenter view")
	cu := resp.Body["current_user"].(map[string]any)
	if cu["is_creator"] != true {
		t.Fatalf("expected creator flag: %v", cu)
	}

	// Second presenter request/approval flow.
	resp = ts.request(bob, "GET", "/api/games/"+gameID+"/access", nil)
	expectStatus(t, resp, 200, "bob access")
	if resp.Body["is_presenter"] != false || resp.Body["request"] != nil {
		t.Fatalf("unexpected initial access: %v", resp.Body)
	}
	resp = ts.request(bob, "POST", "/api/games/"+gameID+"/access/request", nil)
	expectStatus(t, resp, 200, "bob request access")
	reqObj := resp.Body["request"].(map[string]any)
	reqID := reqObj["id"].(string)
	if reqObj["status"] != "pending" || resp.Body["already_presenter"] != false {
		t.Fatalf("unexpected request: %v", resp.Body)
	}
	expectError(t, ts.request(bob, "GET", "/api/games/"+gameID+"/presenter-view", nil), 403, "not_presenter", "bob before approval")
	resp = ts.request(alice, "GET", "/api/games/"+gameID+"/presenters", nil)
	expectStatus(t, resp, 200, "presenters list")
	reqs := resp.Body["requests"].([]any)
	if len(reqs) != 1 || reqs[0].(map[string]any)["id"] != reqID {
		t.Fatalf("request not listed: %s", string(resp.Raw))
	}
	// Bob cannot approve himself.
	expectError(t, ts.request(bob, "POST", "/api/games/"+gameID+"/presenters/requests/"+reqID+"/approve", nil), 403, "not_presenter", "bob approve self")
	expectStatus(t, ts.request(alice, "POST", "/api/games/"+gameID+"/presenters/requests/"+reqID+"/approve", nil), 200, "approve bob")
	resp = ts.request(bob, "GET", "/api/games/"+gameID+"/access", nil)
	if resp.Body["is_presenter"] != true || resp.Body["is_creator"] != false {
		t.Fatalf("bob should be presenter now: %v", resp.Body)
	}
	expectStatus(t, ts.request(bob, "GET", "/api/games/"+gameID+"/presenter-view", nil), 200, "bob presenter view")

	// Creator cannot be removed; bob can be removed and re-added? (keep bob for now)
	expectError(t, ts.request(bob, "DELETE", "/api/games/"+gameID+"/presenters/"+aliceID, nil), 403, "cannot_remove_creator", "remove creator")

	// Teams: 1..N with soft deactivation and ID restoration.
	resp = ts.request(alice, "GET", "/api/games/"+gameID+"/teams", nil)
	expectStatus(t, resp, 200, "list teams")
	teams0 := resp.Body["teams"].([]any)
	if len(teams0) != 3 {
		t.Fatalf("expected 3 teams, got %d", len(teams0))
	}
	idByNumber := map[int]string{}
	for _, item := range teams0 {
		m := item.(map[string]any)
		idByNumber[int(m["number"].(float64))] = m["id"].(string)
		if m["active"] != true {
			t.Fatalf("team should be active: %v", m)
		}
	}
	resp = ts.request(bob, "PUT", "/api/games/"+gameID+"/teams/count", map[string]any{"count": 2})
	expectStatus(t, resp, 200, "set team count 2")
	teams2 := resp.Body["teams"].([]any)
	if len(teams2) != 3 {
		t.Fatalf("teams must not be deleted, got %d", len(teams2))
	}
	for _, item := range teams2 {
		m := item.(map[string]any)
		num := int(m["number"].(float64))
		if m["id"].(string) != idByNumber[num] {
			t.Fatalf("team id changed on shrink")
		}
		if num == 3 && m["active"] != false {
			t.Fatalf("team 3 must be inactive: %v", m)
		}
		if num <= 2 && m["active"] != true {
			t.Fatalf("team %d must stay active: %v", num, m)
		}
	}
	resp = ts.request(alice, "PUT", "/api/games/"+gameID+"/teams/count", map[string]any{"count": 4})
	expectStatus(t, resp, 200, "set team count 4")
	teams4 := resp.Body["teams"].([]any)
	if len(teams4) != 4 {
		t.Fatalf("expected 4 teams, got %d", len(teams4))
	}
	for _, item := range teams4 {
		m := item.(map[string]any)
		num := int(m["number"].(float64))
		if num <= 3 && m["id"].(string) != idByNumber[num] {
			t.Fatalf("team %d ID not restored: %v", num, m)
		}
		if m["active"] != true {
			t.Fatalf("team %d should be reactivated: %v", num, m)
		}
	}
	team1ID := idByNumber[1]

	// Groups and tasks.
	resp = ts.request(alice, "GET", "/api/games/"+gameID+"/tasks", nil)
	expectStatus(t, resp, 200, "list tasks")
	groups := resp.Body["groups"].([]any)
	if len(groups) != 1 || groups[0].(map[string]any)["is_default"] != true {
		t.Fatalf("expected one default group: %s", string(resp.Raw))
	}
	defaultGroupID := groups[0].(map[string]any)["id"].(string)

	resp = ts.request(alice, "POST", "/api/games/"+gameID+"/groups", map[string]any{"name": "Геометрия"})
	expectStatus(t, resp, 201, "create group")
	groupID := resp.Body["group"].(map[string]any)["id"].(string)

	task1 := ts.addTask(alice, gameID, "Задача 1", groupID)
	task1ID := task1["id"].(string)
	// Rename group and task (no Lua invocation).
	expectStatus(t, ts.request(bob, "PATCH", "/api/games/"+gameID+"/groups/"+groupID, map[string]any{"name": "Планиметрия"}), 200, "rename group")
	resp = ts.request(bob, "PATCH", "/api/games/"+gameID+"/tasks/"+task1ID, map[string]any{"title": "Задача 1 (переименована)"})
	expectStatus(t, resp, 200, "rename task")
	if resp.Body["task"].(map[string]any)["title"] != "Задача 1 (переименована)" {
		t.Fatalf("rename did not apply: %v", resp.Body)
	}
	// Delete group: task moves to default group.
	expectStatus(t, ts.request(alice, "DELETE", "/api/games/"+gameID+"/groups/"+groupID, nil), 200, "delete group")
	resp = ts.request(alice, "GET", "/api/games/"+gameID+"/tasks", nil)
	if len(resp.Body["groups"].([]any)) != 1 {
		t.Fatalf("group should be deleted: %s", string(resp.Raw))
	}
	for _, item := range resp.Body["tasks"].([]any) {
		m := item.(map[string]any)
		if m["id"] == task1ID && m["group_id"] != defaultGroupID {
			t.Fatalf("task not moved to default group: %v", m)
		}
	}
	// Create second task and delete it softly.
	task2 := ts.addTask(bob, gameID, "Удалённая задача", "")
	task2ID := task2["id"].(string)
	expectStatus(t, ts.request(alice, "DELETE", "/api/games/"+gameID+"/tasks/"+task2ID, nil), 200, "delete task")
	resp = ts.request(alice, "GET", "/api/games/"+gameID+"/tasks?include_deleted=true", nil)
	foundDeleted := false
	for _, item := range resp.Body["tasks"].([]any) {
		m := item.(map[string]any)
		if m["id"] == task2ID {
			foundDeleted = m["deleted_at"] != nil
		}
	}
	if !foundDeleted {
		t.Fatalf("task soft delete not visible with include_deleted: %s", string(resp.Raw))
	}

	// Materials: protected, attachments with PNG only.
	resp = ts.request(alice, "POST", "/api/games/"+gameID+"/materials", map[string]any{
		"target_type": "task", "target_id": task1ID, "body": "**Секретный ответ**: $x=42$",
	})
	expectStatus(t, resp, 201, "create material")
	materialID := resp.Body["material"].(map[string]any)["id"].(string)
	pngBytes := makePNG(t)
	resp = ts.uploadFiles(alice, gameID, materialID, map[string][]byte{"answer.png": pngBytes})
	expectStatus(t, resp, 201, "upload png")
	files := resp.Body["files"].([]any)
	if len(files) != 1 {
		t.Fatalf("expected 1 file: %s", string(resp.Raw))
	}
	fileObj := files[0].(map[string]any)
	if fileObj["content_type"] != "image/png" || fileObj["original_name"] != "answer.png" || int(fileObj["size_bytes"].(float64)) != len(pngBytes) {
		t.Fatalf("unexpected file DTO: %v", fileObj)
	}
	fileID := fileObj["id"].(string)
	// Fake image rejected by content sniffing.
	resp = ts.uploadFiles(alice, gameID, materialID, map[string][]byte{"evil.png": []byte("not an image at all")})
	expectError(t, resp, 422, "unsupported_file_type", "upload fake png")
	// Stored under a random name on volume.
	gameDir := filepath.Join(ts.storage, gameID)
	diskEntries, err := os.ReadDir(gameDir)
	if err != nil || len(diskEntries) != 1 {
		t.Fatalf("expected 1 stored file in %s, err=%v entries=%v", gameDir, err, diskEntries)
	}
	if strings.Contains(diskEntries[0].Name(), "answer") {
		t.Fatalf("file stored under non-random name %q", diskEntries[0].Name())
	}
	// Presenter-only download, with security headers.
	resp = ts.request(anon, "GET", "/api/games/"+gameID+"/files/"+fileID, nil)
	expectError(t, resp, 401, "unauthorized", "anon download")
	expectError(t, ts.request(carol, "GET", "/api/games/"+gameID+"/files/"+fileID, nil), 403, "not_presenter", "carol download")
	expectError(t, ts.request(carol, "GET", "/api/games/"+gameID+"/materials?target_type=task&target_id="+task1ID, nil), 403, "not_presenter", "carol materials")
	resp = ts.request(bob, "GET", "/api/games/"+gameID+"/files/"+fileID, nil)
	expectStatus(t, resp, 200, "bob download")
	if resp.Header.Get("X-Content-Type-Options") != "nosniff" || resp.Header.Get("Content-Security-Policy") != "default-src 'none'" || resp.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("unexpected file headers: %v", resp.Header)
	}
	if !bytes.Equal(resp.Raw, pngBytes) {
		t.Fatalf("downloaded bytes differ from uploaded")
	}
	// Presenter materials list contains body and files.
	resp = ts.request(alice, "GET", "/api/games/"+gameID+"/materials?target_type=task&target_id="+task1ID, nil)
	expectStatus(t, resp, 200, "list materials")
	mats := resp.Body["materials"].([]any)
	if len(mats) != 1 || mats[0].(map[string]any)["body"] != "**Секретный ответ**: $x=42$" {
		t.Fatalf("unexpected materials: %s", string(resp.Raw))
	}
	// Class view never contains materials or their text.
	classRaw := string(ts.request(anon, "GET", classURL, nil).Raw)
	for _, forbidden := range []string{"Секретный ответ", materialID, fileID, "materials"} {
		if strings.Contains(classRaw, forbidden) {
			t.Fatalf("class view leaks material data %q: %s", forbidden, classRaw)
		}
	}

	// Attempt before round: Lua business error -> 422, nothing persisted.
	resp = ts.request(alice, "POST", "/api/games/"+gameID+"/attempts", map[string]any{
		"team_id": team1ID, "task_id": task1ID, "score": 10, "outcome": "scored", "action_id": "att-before-round",
	})
	expectError(t, resp, 422, "rejected", "attempt outside round")
	var attemptCount int
	if err := ts.pool.QueryRow(context.Background(), `SELECT count(*) FROM attempts WHERE game_id = $1`, gameID).Scan(&attemptCount); err != nil {
		t.Fatal(err)
	}
	if attemptCount != 0 {
		t.Fatalf("failed Lua attempt must not be persisted, count=%d", attemptCount)
	}

	// Start round via custom action.
	resp = ts.request(alice, "POST", "/api/games/"+gameID+"/actions", map[string]any{
		"type": "round.start", "payload": map[string]any{"round": 1}, "action_id": "start-1",
	})
	expectStatus(t, resp, 200, "start round")
	if resp.Body["ok"] != true {
		t.Fatalf("unexpected action response: %s", string(resp.Raw))
	}
	revAfterStart := resp.Body["revision"].(float64)
	if revAfterStart <= 0 {
		t.Fatalf("expected positive revision: %v", revAfterStart)
	}
	// Idempotent replay returns same revision/result without invoking Lua again.
	resp = ts.request(alice, "POST", "/api/games/"+gameID+"/actions", map[string]any{
		"type": "round.start", "payload": map[string]any{"round": 1}, "action_id": "start-1",
	})
	expectStatus(t, resp, 200, "replay start round")
	if resp.Body["revision"].(float64) != revAfterStart || resp.Body["action_id"] != "start-1" {
		t.Fatalf("idempotent replay mismatch: %s", string(resp.Raw))
	}
	// New action while round active -> ctx.fail message.
	resp = ts.request(alice, "POST", "/api/games/"+gameID+"/actions", map[string]any{
		"type": "round.start", "payload": map[string]any{"round": 1}, "action_id": "start-2",
	})
	expectError(t, resp, 422, "rejected", "start round twice")
	if !strings.Contains(resp.Body["error"].(map[string]any)["message"].(string), "Раунд уже идёт") {
		t.Fatalf("expected user-facing Lua message, got %s", string(resp.Raw))
	}
	// Unknown action type rejected.
	expectError(t, ts.request(alice, "POST", "/api/games/"+gameID+"/actions", map[string]any{"type": "nope", "action_id": "nope-1"}), 422, "rejected", "unknown action")

	cv = ts.classView(gameID)
	cvLua = cv["lua_view"].(map[string]any)
	if cvLua["phase"] != "round" || cvLua["round"].(float64) != 1 || cvLua["deadline_ms"].(float64) <= 0 {
		t.Fatalf("unexpected class view after start: %v", cvLua)
	}

	// Attempt success (alice, 10 points, team 1).
	resp = ts.request(alice, "POST", "/api/games/"+gameID+"/attempts", map[string]any{
		"team_id": team1ID, "task_id": task1ID, "score": 10, "outcome": "scored", "action_id": "att-1",
		"payload": map[string]any{"note": "quick"},
	})
	expectStatus(t, resp, 201, "create attempt")
	att1 := resp.Body["attempt"].(map[string]any)
	att1ID := att1["id"].(string)
	revAfterAtt1 := resp.Body["revision"].(float64)
	if att1["score"].(float64) != 10 || att1["outcome"] != "scored" || resp.Body["created"] != true {
		t.Fatalf("unexpected attempt: %s", string(resp.Raw))
	}
	// Replay same action_id is idempotent.
	resp = ts.request(alice, "POST", "/api/games/"+gameID+"/attempts", map[string]any{
		"team_id": team1ID, "task_id": task1ID, "score": 10, "outcome": "scored", "action_id": "att-1",
	})
	expectStatus(t, resp, 200, "replay attempt")
	if resp.Body["created"] != false || resp.Body["attempt"].(map[string]any)["id"] != att1ID || resp.Body["revision"].(float64) != revAfterAtt1 {
		t.Fatalf("idempotent attempt replay mismatch: %s", string(resp.Raw))
	}
	if err := ts.pool.QueryRow(context.Background(), `SELECT count(*) FROM attempts WHERE game_id = $1`, gameID).Scan(&attemptCount); err != nil {
		t.Fatal(err)
	}
	if attemptCount != 1 {
		t.Fatalf("duplicate attempt created: count=%d", attemptCount)
	}

	// Failed attempt by bob for team 1: penalty 5.
	resp = ts.request(bob, "POST", "/api/games/"+gameID+"/attempts", map[string]any{
		"team_id": team1ID, "task_id": task1ID, "score": 0, "outcome": "failed", "action_id": "att-2",
	})
	expectStatus(t, resp, 201, "create failed attempt")
	att2ID := resp.Body["attempt"].(map[string]any)["id"].(string)

	scoreOf := func(teamID string) float64 {
		cv := ts.classView(gameID)
		for _, item := range cv["lua_view"].(map[string]any)["scores"].([]any) {
			m := item.(map[string]any)
			if m["team_id"] == teamID {
				return m["score"].(float64)
			}
		}
		return -9999
	}
	if s := scoreOf(team1ID); s != 5 {
		t.Fatalf("after scored(10)+failed(-5) expected score 5, got %v", s)
	}

	// Cancel failed attempt (by bob): restores score to 10, record remains.
	resp = ts.request(bob, "POST", "/api/games/"+gameID+"/attempts/"+att2ID+"/cancel", map[string]any{
		"reason": "ошибка ввода", "action_id": "cancel-1",
	})
	expectStatus(t, resp, 200, "cancel attempt")
	cancelled := resp.Body["attempt"].(map[string]any)
	if cancelled["cancelled_at"] == nil || cancelled["cancel_reason"] != "ошибка ввода" || resp.Body["created"] != true {
		t.Fatalf("unexpected cancel response: %s", string(resp.Raw))
	}
	if s := scoreOf(team1ID); s != 10 {
		t.Fatalf("after cancel expected score 10, got %v", s)
	}
	// Replay same cancel action_id idempotent; different action_id conflicts.
	resp = ts.request(bob, "POST", "/api/games/"+gameID+"/attempts/"+att2ID+"/cancel", map[string]any{"action_id": "cancel-1"})
	expectStatus(t, resp, 200, "replay cancel")
	if resp.Body["created"] != false {
		t.Fatalf("expected idempotent cancel replay: %s", string(resp.Raw))
	}
	expectError(t, ts.request(bob, "POST", "/api/games/"+gameID+"/attempts/"+att2ID+"/cancel", map[string]any{"action_id": "cancel-other"}), 409, "attempt_already_cancelled", "cancel with different action_id")
	// Attempt record still exists in DB.
	var stored int
	if err := ts.pool.QueryRow(context.Background(), `SELECT count(*) FROM attempts WHERE id = $1 AND cancelled_at IS NOT NULL`, att2ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != 1 {
		t.Fatalf("cancelled attempt record must remain, stored=%d", stored)
	}
	// Inactive team / deleted task attempts rejected without persistence.
	expectError(t, ts.request(alice, "POST", "/api/games/"+gameID+"/attempts", map[string]any{
		"team_id": team1ID, "task_id": task2ID, "score": 1, "outcome": "scored", "action_id": "att-deleted",
	}), 422, "task_deleted", "attempt on deleted task")

	// History: filters and access.
	expectError(t, ts.request(carol, "GET", "/api/games/"+gameID+"/history", nil), 403, "not_presenter", "carol history")
	resp = ts.request(alice, "GET", "/api/games/"+gameID+"/history", nil)
	expectStatus(t, resp, 200, "history")
	if len(resp.Body["items"].([]any)) == 0 {
		t.Fatal("history is empty")
	}
	resp = ts.request(alice, "GET", "/api/games/"+gameID+"/history?event_type=attempt.cancelled&presenter_id="+bobID, nil)
	expectStatus(t, resp, 200, "history cancelled filter")
	items := resp.Body["items"].([]any)
	if len(items) == 0 {
		t.Fatalf("expected cancelled attempt in history: %s", string(resp.Raw))
	}
	for _, it := range items {
		m := it.(map[string]any)
		if m["event_type"] != "attempt.cancelled" {
			t.Fatalf("unexpected history item type: %v", m)
		}
		if m["actor"].(map[string]any)["id"] != bobID {
			t.Fatalf("unexpected history actor: %v", m)
		}
	}
	resp = ts.request(alice, "GET", "/api/games/"+gameID+"/history?event_type=score.updated&team_id="+team1ID, nil)
	expectStatus(t, resp, 200, "history score events")
	items = resp.Body["items"].([]any)
	if len(items) < 3 {
		t.Fatalf("expected score.updated events (attempt, failed, cancel), got %d: %s", len(items), string(resp.Raw))
	}
	for _, it := range items {
		m := it.(map[string]any)
		data := m["data"].(map[string]any)
		if m["event_type"] != "score.updated" || data["team_id"] != team1ID {
			t.Fatalf("unexpected filtered event: %v", m)
		}
	}

	// Settings change during round rejected by Lua (business error, no change).
	getSettings := func() map[string]any {
		r := ts.request(alice, "GET", "/api/games/"+gameID+"/settings", nil)
		expectStatus(t, r, 200, "get settings")
		return r.Body
	}
	beforeSettings := getSettings()
	expectError(t, ts.request(alice, "PUT", "/api/games/"+gameID+"/settings", map[string]any{"rounds": 3, "round_duration": 2, "penalty": 5}), 422, "rejected", "settings change during round")
	afterSettings := getSettings()
	if fmt.Sprint(beforeSettings["settings"]) != fmt.Sprint(afterSettings["settings"]) || beforeSettings["revision"].(float64) != afterSettings["revision"].(float64) {
		t.Fatalf("settings changed despite rejected Lua callback: before=%v after=%v", beforeSettings, afterSettings)
	}
	// Finish round manually, then settings change accepted.
	expectStatus(t, ts.request(alice, "POST", "/api/games/"+gameID+"/actions", map[string]any{"type": "round.finish", "action_id": "finish-1"}), 200, "finish round")
	cv = ts.classView(gameID)
	if cv["lua_view"].(map[string]any)["phase"] != "idle" {
		t.Fatalf("round should be finished: %v", cv["lua_view"])
	}
	resp = ts.request(alice, "PUT", "/api/games/"+gameID+"/settings", map[string]any{"rounds": 2, "round_duration": 30, "penalty": 3})
	expectStatus(t, resp, 200, "update settings after round")
	if resp.Body["revision"].(float64) <= beforeSettings["revision"].(float64) {
		t.Fatalf("revision should increase on settings change: %v -> %v", beforeSettings["revision"], resp.Body["revision"])
	}
	settingsNow := getSettings()
	sm := settingsNow["settings"].(map[string]any)
	if sm["penalty"].(float64) != 3 || sm["round_duration"].(float64) != 30 {
		t.Fatalf("settings not updated: %v", sm)
	}
	// Invalid settings rejected by Lua validation.
	expectError(t, ts.request(alice, "PUT", "/api/games/"+gameID+"/settings", map[string]any{"rounds": 0}), 422, "rejected", "invalid settings")
	if got := getSettings(); fmt.Sprint(got["settings"]) != fmt.Sprint(settingsNow["settings"]) {
		t.Fatalf("invalid settings changed stored value: %v", got)
	}

	// Manual state edit + audit + Lua view reflects it.
	resp = ts.request(bob, "GET", "/api/games/"+gameID+"/state", nil)
	expectStatus(t, resp, 200, "get state")
	stateVal := resp.Body["state"].(map[string]any)
	stateVal["manual_marker"] = "edited-by-bob"
	if scores, ok := stateVal["scores"].(map[string]any); ok {
		scores[team1ID] = 42
	}
	resp = ts.request(bob, "PUT", "/api/games/"+gameID+"/state", map[string]any{"state": stateVal, "reason": "аварийное редактирование"})
	expectStatus(t, resp, 200, "edit state")
	resp = ts.request(alice, "GET", "/api/games/"+gameID+"/state", nil)
	expectStatus(t, resp, 200, "get state after edit")
	audit := resp.Body["audit"].([]any)
	if len(audit) != 1 {
		t.Fatalf("expected one audit record, got %d", len(audit))
	}
	a0 := audit[0].(map[string]any)
	if a0["reason"] != "аварийное редактирование" || a0["author"].(map[string]any)["id"] != bobID {
		t.Fatalf("unexpected audit record: %v", a0)
	}
	oldState, _ := a0["old_state"].(map[string]any)
	newState, _ := a0["new_state"].(map[string]any)
	if oldState == nil || oldState["manual_marker"] != nil || newState == nil || newState["manual_marker"] != "edited-by-bob" {
		t.Fatalf("audit old/new state mismatch: %v raw=%s", a0, string(resp.Raw))
	}
	if s := scoreOf(team1ID); s != 42 {
		t.Fatalf("class view does not reflect manually edited state: score=%v", s)
	}

	// Finish game: read-only afterwards, appears in finished list.
	expectStatus(t, ts.request(alice, "POST", "/api/games/"+gameID+"/finish", nil), 200, "finish game")
	resp = ts.request(anon, "GET", "/api/games?finished=true", nil)
	expectStatus(t, resp, 200, "list finished")
	found := false
	for _, it := range resp.Body["games"].([]any) {
		if it.(map[string]any)["id"] == gameID {
			found = true
		}
	}
	if !found {
		t.Fatalf("finished game not listed: %s", string(resp.Raw))
	}
	resp = ts.request(anon, "GET", "/api/games", nil)
	for _, it := range resp.Body["games"].([]any) {
		if it.(map[string]any)["id"] == gameID {
			t.Fatalf("finished game listed among active games")
		}
	}
	cv = ts.classView(gameID)
	if cv["game"].(map[string]any)["finished"] != true {
		t.Fatalf("class view finished flag not set: %v", cv["game"])
	}
	// Finished game mutations -> 409 game_finished.
	expectError(t, ts.request(alice, "POST", "/api/games/"+gameID+"/actions", map[string]any{"type": "round.start", "action_id": "after-finish"}), 409, "game_finished", "action after finish")
	expectError(t, ts.request(alice, "PUT", "/api/games/"+gameID+"/teams/count", map[string]any{"count": 3}), 409, "game_finished", "team count after finish")
	expectError(t, ts.request(alice, "POST", "/api/games/"+gameID+"/tasks", map[string]any{"title": "x"}), 409, "game_finished", "task after finish")
	expectError(t, ts.request(alice, "PUT", "/api/games/"+gameID+"/state", map[string]any{"state": map[string]any{}}), 409, "game_finished", "state edit after finish")
	expectError(t, ts.request(alice, "PUT", "/api/games/"+gameID+"/settings", map[string]any{"rounds": 2}), 409, "game_finished", "settings after finish")
	expectError(t, ts.request(alice, "POST", "/api/games/"+gameID+"/materials", map[string]any{"target_type": "game", "body": "x"}), 409, "game_finished", "material after finish")
	expectError(t, ts.request(alice, "POST", "/api/games/"+gameID+"/attempts", map[string]any{
		"team_id": team1ID, "task_id": task1ID, "score": 1, "outcome": "scored", "action_id": "after-finish-att",
	}), 409, "game_finished", "attempt after finish")
	// Game still readable by class after finish.
	expectStatus(t, ts.request(anon, "GET", classURL, nil), 200, "class view after finish")
}

func TestAdminDeleteFinishedGame(t *testing.T) {
	ts := newStack(t)
	admin, _ := ts.devLogin("admin", true)
	alice, _ := ts.devLogin("alice", false)
	anon := newHTTPClient(t)
	ts.activateType(admin, "example-game", "universal", true)

	gameID, _ := ts.createGame(alice, "Удаляемая игра", "example-game", 2, map[string]any{
		"rounds": 2, "round_duration": 2, "penalty": 5,
	})
	gamePath := "/api/games/" + gameID

	// Stored files belong to the game directory and must be removed with the game.
	gameDir := filepath.Join(ts.storage, gameID)
	if err := os.MkdirAll(gameDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gameDir, "attachment.bin"), []byte("payload"), 0o640); err != nil {
		t.Fatal(err)
	}

	// Only administrators may delete; anonymous and regular users are rejected.
	expectError(t, ts.request(anon, "DELETE", gamePath, nil), 401, "unauthorized", "anon delete game")
	expectError(t, ts.request(alice, "DELETE", gamePath, nil), 403, "admin_required", "non-admin delete game")

	// Active games cannot be deleted.
	expectError(t, ts.request(admin, "DELETE", gamePath, nil), 409, "game_not_finished", "delete active game")
	expectStatus(t, ts.request(anon, "GET", gamePath+"/class-view", nil), 200, "active game still exists")

	// Finish first, then the administrator can delete it permanently.
	expectStatus(t, ts.request(alice, "POST", gamePath+"/finish", nil), 200, "finish game")
	expectStatus(t, ts.request(admin, "DELETE", gamePath, nil), 200, "admin delete finished game")

	expectError(t, ts.request(anon, "GET", gamePath+"/class-view", nil), 404, "game_not_found", "class view after delete")
	expectError(t, ts.request(admin, "DELETE", gamePath, nil), 404, "game_not_found", "delete missing game")

	resp := ts.request(anon, "GET", "/api/games?finished=true", nil)
	expectStatus(t, resp, 200, "list finished after delete")
	for _, item := range resp.Body["games"].([]any) {
		if item.(map[string]any)["id"] == gameID {
			t.Fatalf("deleted game still listed as finished: %s", string(resp.Raw))
		}
	}

	var gameCount int
	if err := ts.pool.QueryRow(context.Background(), `SELECT count(*) FROM games WHERE id = $1`, gameID).Scan(&gameCount); err != nil {
		t.Fatal(err)
	}
	if gameCount != 0 {
		t.Fatalf("deleted game row remains: count=%d", gameCount)
	}
	if _, err := os.Stat(gameDir); !os.IsNotExist(err) {
		t.Fatalf("game storage directory was not removed: %v", err)
	}
	err := ts.svc.Runtime.Submit(context.Background(), uuid.MustParse(gameID), func(context.Context, *runtime.Session) error {
		return nil
	})
	if !errors.Is(err, runtime.ErrNotRunning) {
		t.Fatalf("game runtime actor still registered after delete: %v", err)
	}
}

func TestSettingsInvalidRejected(t *testing.T) {
	ts := newStack(t)
	admin, _ := ts.devLogin("admin", true)
	alice, _ := ts.devLogin("alice", false)
	ts.activateType(admin, "example-game", "universal", true)
	gameID, _ := ts.createGame(alice, "Настройки", "example-game", 2, map[string]any{"rounds": 2, "round_duration": 10, "penalty": 1})
	// Creating with invalid settings is rejected by Lua on_create.
	resp := ts.request(alice, "POST", "/api/games", map[string]any{
		"name": "Плохая", "type_id": "example-game", "team_count": 2, "settings": map[string]any{"rounds": 0},
	})
	expectError(t, resp, 422, "rejected", "create with invalid settings")
	// Changing settings to invalid value rejected by on_settings_change.
	resp = ts.request(alice, "PUT", "/api/games/"+gameID+"/settings", map[string]any{"rounds": 0})
	expectError(t, resp, 422, "rejected", "invalid settings update")
	// Settings unchanged.
	resp = ts.request(alice, "GET", "/api/games/"+gameID+"/settings", nil)
	expectStatus(t, resp, 200, "get settings")
	if s := resp.Body["settings"].(map[string]any); s["rounds"].(float64) != 2 {
		t.Fatalf("settings should be unchanged: %v", s)
	}
}

func TestAdminTypesAndRuntimeRestore(t *testing.T) {
	ts := newStack(t)
	admin, _ := ts.devLogin("admin", true)
	alice, aliceID := ts.devLogin("alice", false)
	ts.activateType(admin, "example-game", "universal", true)

	// Create game with 1-second rounds to exercise timer + restore.
	gameID, _ := ts.createGame(alice, "Таймеры", "example-game", 2, map[string]any{"rounds": 2, "round_duration": 4, "penalty": 5})
	task := ts.addTask(alice, gameID, "Задача", "")
	taskID := task["id"].(string)

	// Start round 1, then edit state to make deadline in the past.
	resp := ts.request(alice, "POST", "/api/games/"+gameID+"/actions", map[string]any{"type": "round.start", "action_id": "s1"})
	expectStatus(t, resp, 200, "start round")
	resp = ts.request(alice, "GET", "/api/games/"+gameID+"/state", nil)
	expectStatus(t, resp, 200, "get state")
	state := resp.Body["state"].(map[string]any)
	state["deadline_ms"] = float64(time.Now().Add(700 * time.Millisecond).UnixMilli())
	resp = ts.request(alice, "PUT", "/api/games/"+gameID+"/state", map[string]any{"state": state, "reason": "ускорить таймер"})
	expectStatus(t, resp, 200, "edit state deadline")

	// Simulate backend restart: shut down old runtime manager, build a new one,
	// restore all games, and check on_restore re-arms the timer from state.
	ts.svc.Runtime.Shutdown()
	ts.svc.InitRuntime()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ts.svc.Runtime.RestoreAll(ctx)
	var runtimeErr *string
	if err := ts.pool.QueryRow(ctx, `SELECT runtime_error FROM games WHERE id = $1`, gameID).Scan(&runtimeErr); err != nil {
		t.Fatal(err)
	}
	if runtimeErr != nil {
		t.Fatalf("unexpected restore error: %s", *runtimeErr)
	}

	// Timer should fire and finish the round (phase idle, round 1).
	deadline := time.Now().Add(5 * time.Second)
	var finalView map[string]any
	for {
		cv := ts.classView(gameID)
		finalView = cv["lua_view"].(map[string]any)
		if finalView["phase"] == "idle" && finalView["round"].(float64) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timer did not fire after restore; view=%v", finalView)
		}
		time.Sleep(100 * time.Millisecond)
	}
	// Timer-fired round end must be recorded via Lua public event.
	resp = ts.request(alice, "GET", "/api/games/"+gameID+"/history?event_type=round.finished", nil)
	expectStatus(t, resp, 200, "history round.finished")
	items := resp.Body["items"].([]any)
	if len(items) == 0 {
		t.Fatalf("expected round.finished event after timer")
	}
	foundTimer := false
	for _, it := range items {
		data := it.(map[string]any)["data"].(map[string]any)
		if data["reason"] == "timer" && data["round"].(float64) == 1 {
			foundTimer = true
		}
	}
	if !foundTimer {
		t.Fatalf("expected timer-driven round.finished, got: %s", string(resp.Raw))
	}

	// Runtime diagnostics: break state so on_restore fails, verify runtime_error
	// surfaces without overwriting state, then recover manually.
	resp = ts.request(alice, "GET", "/api/games/"+gameID+"/state", nil)
	expectStatus(t, resp, 200, "get state before breaking")
	goodState := resp.Body["state"].(map[string]any)
	resp = ts.request(alice, "PUT", "/api/games/"+gameID+"/state", map[string]any{"state": "broken-not-an-object", "reason": "проверка диагностики"})
	expectStatus(t, resp, 200, "break state")
	expectStatus(t, ts.request(alice, "POST", "/api/games/"+gameID+"/runtime/retry", nil), 200, "retry runtime (expected fail)")
	// Retry response should report failure and message; class view reports unavailable.
	r := ts.request(alice, "POST", "/api/games/"+gameID+"/runtime/retry", nil)
	if r.Body["ok"] != false || r.Body["runtime_error"] == nil {
		t.Fatalf("expected failed retry diagnostics: %s", string(r.Raw))
	}
	cv := ts.classView(gameID)
	if cv["unavailable"] != true {
		t.Fatalf("expected unavailable=true after broken state restore: %v", cv)
	}
	// Presenter view surfaces runtime_error.
	pv := ts.request(alice, "GET", "/api/games/"+gameID+"/presenter-view", nil)
	expectStatus(t, pv, 200, "presenter view with runtime error")
	if pv.Body["runtime_error"] == nil {
		t.Fatalf("expected runtime_error in presenter view: %s", string(pv.Raw))
	}
	// Actions while runtime unavailable -> 409 runtime_unavailable.
	expectError(t, ts.request(alice, "POST", "/api/games/"+gameID+"/attempts", map[string]any{
		"team_id": uuid.NewString(), "task_id": taskID, "score": 1, "outcome": "scored", "action_id": "x",
	}), 409, "runtime_unavailable", "attempt while runtime broken")
	// Manual recovery: restore good state, retry succeeds.
	resp = ts.request(alice, "PUT", "/api/games/"+gameID+"/state", map[string]any{"state": goodState, "reason": "восстановление"})
	expectStatus(t, resp, 200, "restore good state")
	r = ts.request(alice, "POST", "/api/games/"+gameID+"/runtime/retry", nil)
	expectStatus(t, r, 200, "retry runtime after recovery")
	if r.Body["ok"] != true {
		t.Fatalf("expected successful retry: %s", string(r.Raw))
	}
	cv = ts.classView(gameID)
	if cv["unavailable"] != false {
		t.Fatalf("game should be available after recovery: %v", cv)
	}

	// Second presenter removal + creator protection.
	bob, bobID := ts.devLogin("bob", false)
	resp = ts.request(bob, "POST", "/api/games/"+gameID+"/access/request", nil)
	expectStatus(t, resp, 200, "bob request")
	reqID := resp.Body["request"].(map[string]any)["id"].(string)
	expectStatus(t, ts.request(alice, "POST", "/api/games/"+gameID+"/presenters/requests/"+reqID+"/approve", nil), 200, "approve bob")
	expectStatus(t, ts.request(alice, "DELETE", "/api/games/"+gameID+"/presenters/"+bobID, nil), 200, "remove bob")
	expectError(t, ts.request(bob, "GET", "/api/games/"+gameID+"/presenter-view", nil), 403, "not_presenter", "removed bob")
	expectError(t, ts.request(bob, "DELETE", "/api/games/"+gameID+"/presenters/"+aliceID, nil), 403, "not_presenter", "removed bob cannot remove creator")

	// Rejected request flow.
	carol, _ := ts.devLogin("carol", false)
	resp = ts.request(carol, "POST", "/api/games/"+gameID+"/access/request", nil)
	expectStatus(t, resp, 200, "carol request")
	req2 := resp.Body["request"].(map[string]any)["id"].(string)
	expectStatus(t, ts.request(alice, "POST", "/api/games/"+gameID+"/presenters/requests/"+req2+"/reject", nil), 200, "reject carol")
	resp = ts.request(carol, "GET", "/api/games/"+gameID+"/access", nil)
	if resp.Body["is_presenter"] != false || resp.Body["request"].(map[string]any)["status"] != "rejected" {
		t.Fatalf("expected rejected request: %s", string(resp.Raw))
	}

	// Type deactivation: existing game is unaffected, new games blocked.
	ts.activateType(admin, "example-game", "universal", false)
	resp = ts.request(admin, "GET", "/api/game-types", nil)
	if n := len(resp.Body["types"].([]any)); n != 0 {
		t.Fatalf("deactivated type still listed: %s", string(resp.Raw))
	}
	resp = ts.request(alice, "POST", "/api/games", map[string]any{"name": "Нельзя", "type_id": "example-game", "team_count": 2, "settings": map[string]any{}})
	expectError(t, resp, 400, "type_inactive", "create game with inactive type")
	// Existing game still works.
	cv = ts.classView(gameID)
	if cv["unavailable"] == true {
		t.Fatalf("deactivated type must not break existing game")
	}
}

// ---------- WebSocket integration ----------

type wsClient struct {
	conn *websocket.Conn
	msgs chan map[string]any
	errs chan error
	mu   sync.Mutex
	stop chan struct{}

	seenMu sync.Mutex
	seen   map[string]bool
}

func (ts *testStack) dialWS(c *http.Client, gameID, role, tabID string, autoPing bool) *wsClient {
	ts.t.Helper()
	wsURL := "ws" + strings.TrimPrefix(ts.baseURL, "http") + "/api/ws?game_id=" + url.QueryEscape(gameID) + "&role=" + url.QueryEscape(role) + "&tab_id=" + url.QueryEscape(tabID)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	opts := &websocket.DialOptions{HTTPClient: c}
	if c != nil && c.Jar != nil {
		// cookiejar only attaches cookies to http/https URLs, so forward the
		// session cookie explicitly for the ws:// handshake.
		if base, err := url.Parse(ts.baseURL); err == nil {
			if cookies := c.Jar.Cookies(base); len(cookies) > 0 {
				parts := make([]string, 0, len(cookies))
				for _, ck := range cookies {
					parts = append(parts, ck.Name+"="+ck.Value)
				}
				opts.HTTPHeader = http.Header{"Cookie": {strings.Join(parts, "; ")}}
			}
		}
	}
	conn, _, err := websocket.Dial(ctx, wsURL, opts)
	if err != nil {
		ts.t.Fatalf("dial ws %s: %v", wsURL, err)
	}
	w := &wsClient{conn: conn, msgs: make(chan map[string]any, 256), errs: make(chan error, 4), stop: make(chan struct{}), seen: map[string]bool{}}
	go func() {
		for {
			_, data, err := conn.Read(context.Background())
			if err != nil {
				select {
				case w.errs <- err:
				default:
				}
				return
			}
			var m map[string]any
			if json.Unmarshal(data, &m) == nil {
				if m["type"] == "event" {
					if ev, ok := m["event"].(map[string]any); ok {
						if et, ok := ev["event_type"].(string); ok {
							w.seenMu.Lock()
							w.seen[et] = true
							w.seenMu.Unlock()
						}
					}
				}
				select {
				case w.msgs <- m:
				default:
				}
			}
		}
	}()
	if autoPing {
		go func() {
			ticker := time.NewTicker(250 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-w.stop:
					return
				case <-ticker.C:
					w.mu.Lock()
					writeCtx, cancel := context.WithTimeout(context.Background(), time.Second)
					_ = conn.Write(writeCtx, websocket.MessageText, []byte(`{"type":"ping"}`))
					cancel()
					w.mu.Unlock()
				}
			}
		}()
	}
	ts.t.Cleanup(func() {
		w.close()
	})
	return w
}

func (w *wsClient) send(v any) {
	b, _ := json.Marshal(v)
	w.mu.Lock()
	defer w.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = w.conn.Write(ctx, websocket.MessageText, b)
}

func (w *wsClient) close() {
	select {
	case <-w.stop:
		return
	default:
		close(w.stop)
	}
	_ = w.conn.Close(websocket.StatusNormalClosure, "bye")
	_ = w.conn.CloseNow()
}

func (w *wsClient) waitFor(t *testing.T, what string, timeout time.Duration, pred func(map[string]any) bool) map[string]any {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case m := <-w.msgs:
			if pred(m) {
				return m
			}
		case err := <-w.errs:
			t.Fatalf("ws closed while waiting for %s: %v", what, err)
			return nil
		case <-deadline:
			t.Fatalf("timeout waiting for ws message: %s", what)
			return nil
		}
	}
}

func (w *wsClient) waitType(t *testing.T, typ string) map[string]any {
	return w.waitFor(t, "type="+typ, 3*time.Second, func(m map[string]any) bool { return m["type"] == typ })
}

func (w *wsClient) waitEvent(t *testing.T, eventType string) map[string]any {
	return w.waitFor(t, "event="+eventType, 3*time.Second, func(m map[string]any) bool {
		if m["type"] != "event" {
			return false
		}
		ev, _ := m["event"].(map[string]any)
		return ev != nil && ev["event_type"] == eventType
	})
}

func (w *wsClient) sawEvent(eventType string) bool {
	w.seenMu.Lock()
	defer w.seenMu.Unlock()
	return w.seen[eventType]
}

func (w *wsClient) waitSeenEvent(t *testing.T, eventType string, timeout time.Duration) {
	t.Helper()
	waitUntil(t, timeout, func() bool { return w.sawEvent(eventType) }, "event "+eventType)
}

func (w *wsClient) assertNoEventsOfType(t *testing.T, forbidden ...string) {
	t.Helper()
	time.Sleep(300 * time.Millisecond)
	w.seenMu.Lock()
	defer w.seenMu.Unlock()
	for _, f := range forbidden {
		if w.seen[f] {
			t.Fatalf("received forbidden event %q", f)
		}
	}
}

func TestWebSocketRealtimeLocks(t *testing.T) {
	ts := newStack(t)
	anon := newHTTPClient(t)
	admin, _ := ts.devLogin("admin", true)
	alice, _ := ts.devLogin("alice", false)
	bob, _ := ts.devLogin("bob", false)
	ts.activateType(admin, "probe-game", "custom", true)
	gameID, _ := ts.createGame(alice, "WS игра", "probe-game", 2, map[string]any{})
	// Add bob as presenter.
	resp := ts.request(bob, "POST", "/api/games/"+gameID+"/access/request", nil)
	expectStatus(t, resp, 200, "bob request")
	reqID := resp.Body["request"].(map[string]any)["id"].(string)
	expectStatus(t, ts.request(alice, "POST", "/api/games/"+gameID+"/presenters/requests/"+reqID+"/approve", nil), 200, "approve bob")
	task := ts.addTask(alice, gameID, "WS задача", "")
	taskID := task["id"].(string)
	resp = ts.request(alice, "GET", "/api/games/"+gameID+"/teams", nil)
	expectStatus(t, resp, 200, "teams")
	teams := resp.Body["teams"].([]any)
	team1ID := teams[0].(map[string]any)["id"].(string)
	team2ID := teams[1].(map[string]any)["id"].(string)

	// Unauthorized/nonexistent WS handshakes are rejected with HTTP errors.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	_, respHTTP, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.baseURL, "http")+"/api/ws?game_id="+gameID+"&role=presenter&tab_id=x", &websocket.DialOptions{HTTPClient: anon})
	cancel()
	if err == nil || respHTTP == nil || respHTTP.StatusCode != 401 {
		t.Fatalf("expected 401 for anonymous presenter WS, err=%v resp=%v", err, respHTTP)
	}
	ctx, cancel = context.WithTimeout(context.Background(), 2*time.Second)
	_, respHTTP, err = websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.baseURL, "http")+"/api/ws?game_id="+uuid.NewString()+"&role=class&tab_id=x", &websocket.DialOptions{HTTPClient: anon})
	cancel()
	if err == nil || respHTTP == nil || respHTTP.StatusCode != 404 {
		t.Fatalf("expected 404 for missing game class WS, err=%v resp=%v", err, respHTTP)
	}

	classWS := ts.dialWS(anon, gameID, "class", "class-tab-1", true)
	aliceWS := ts.dialWS(alice, gameID, "presenter", "alice-tab-a", true)
	aliceWS2 := ts.dialWS(alice, gameID, "presenter", "alice-tab-a2", true)
	bobWS := ts.dialWS(bob, gameID, "presenter", "bob-tab-b", true)

	hello := classWS.waitType(t, "hello")
	if hello["role"] != "class" || hello["tab_id"] != "class-tab-1" {
		t.Fatalf("unexpected class hello: %v", hello)
	}
	aliceWS.waitType(t, "hello")
	aliceWS.waitType(t, "locks")
	bobWS.waitType(t, "hello")
	// Presence snapshot should include all three presenter tabs eventually.
	pres := bobWS.waitFor(t, "presence with 3 tabs", 3*time.Second, func(m map[string]any) bool {
		if m["type"] != "presence" {
			return false
		}
		tabs, _ := m["tabs"].([]any)
		return len(tabs) == 3
	})
	tabIDs := map[string]bool{}
	for _, item := range pres["tabs"].([]any) {
		tabIDs[item.(map[string]any)["tab_id"].(string)] = true
	}
	for _, want := range []string{"alice-tab-a", "alice-tab-a2", "bob-tab-b"} {
		if !tabIDs[want] {
			t.Fatalf("presence missing tab %s: %v", want, pres)
		}
	}
	// GET /presenters exposes presence tabs too.
	pv := ts.request(alice, "GET", "/api/games/"+gameID+"/presenters", nil)
	expectStatus(t, pv, 200, "presenters with presence")
	presCount := 0
	for _, p := range pv.Body["presenters"].([]any) {
		presCount += len(p.(map[string]any)["tabs"].([]any))
	}
	if presCount != 3 {
		t.Fatalf("expected 3 presence tabs in /presenters, got %d", presCount)
	}

	// Audience routing: probe action emits internal, presenters, public events.
	resp = ts.request(alice, "POST", "/api/games/"+gameID+"/actions", map[string]any{"type": "probe", "action_id": "p1"})
	expectStatus(t, resp, 200, "probe action")
	pubEv := classWS.waitEvent(t, "probe.public")
	ev := pubEv["event"].(map[string]any)
	if ev["audience"] != "public" || ev["data"].(map[string]any)["note"] != "public-only" {
		t.Fatalf("unexpected public event: %v", ev)
	}
	aliceWS.waitSeenEvent(t, "probe.public", 2*time.Second)
	aliceWS.waitSeenEvent(t, "probe.presenters", 2*time.Second)
	bobWS.waitSeenEvent(t, "probe.public", 2*time.Second)
	bobWS.waitSeenEvent(t, "probe.presenters", 2*time.Second)
	// Internal never reaches any browser; presenters event never reaches class.
	classWS.assertNoEventsOfType(t, "probe.internal", "probe.presenters", "action.executed")
	aliceWS.assertNoEventsOfType(t, "probe.internal")
	bobWS.assertNoEventsOfType(t, "probe.internal")

	// Locks: key (task, team), owner (presenter, tab).
	aliceWS.send(map[string]any{"type": "lock.acquire", "task_id": taskID, "team_id": team1ID})
	res := aliceWS.waitType(t, "lock.result")
	if res["ok"] != true || res["task_id"] != taskID || res["team_id"] != team1ID {
		t.Fatalf("alice lock acquire failed: %v", res)
	}
	// Bob conflicts and sees holder.
	bobWS.send(map[string]any{"type": "lock.acquire", "task_id": taskID, "team_id": team1ID})
	res = bobWS.waitType(t, "lock.result")
	if res["ok"] != false || res["error"] != "locked" {
		t.Fatalf("bob should conflict: %v", res)
	}
	holder := res["holder"].(map[string]any)
	if holder["tab_id"] != "alice-tab-a" || holder["username"] != "alice" {
		t.Fatalf("unexpected lock holder: %v", holder)
	}
	// Same user's other tab also conflicts.
	aliceWS2.send(map[string]any{"type": "lock.acquire", "task_id": taskID, "team_id": team1ID})
	res = aliceWS2.waitType(t, "lock.result")
	if res["ok"] != false || res["error"] != "locked" || res["holder"].(map[string]any)["tab_id"] != "alice-tab-a" {
		t.Fatalf("alice second tab should conflict: %v", res)
	}
	// Different team is independent.
	bobWS.send(map[string]any{"type": "lock.acquire", "task_id": taskID, "team_id": team2ID})
	res = bobWS.waitType(t, "lock.result")
	if res["ok"] != true {
		t.Fatalf("bob lock on other team should succeed: %v", res)
	}
	// Non-owner release does nothing.
	aliceWS2.send(map[string]any{"type": "lock.release", "task_id": taskID, "team_id": team1ID})
	aliceWS2.waitType(t, "lock.result")
	if len(ts.svc.Hub.Locks(uuid.MustParse(gameID))) != 2 {
		t.Fatalf("non-owner release must not drop lock: %+v", ts.svc.Hub.Locks(uuid.MustParse(gameID)))
	}
	// Owner releases; bob can now acquire.
	aliceWS.send(map[string]any{"type": "lock.release", "task_id": taskID, "team_id": team1ID})
	aliceWS.waitType(t, "lock.result")
	bobWS.send(map[string]any{"type": "lock.acquire", "task_id": taskID, "team_id": team1ID})
	res = bobWS.waitType(t, "lock.result")
	if res["ok"] != true {
		t.Fatalf("bob should acquire after release: %v", res)
	}

	// Disconnect releases locks of that tab.
	bobWS.close()
	gid := uuid.MustParse(gameID)
	waitUntil(t, 2*time.Second, func() bool { return len(ts.svc.Hub.Locks(gid)) == 0 }, "bob disconnect releases both locks")
	aliceWS.send(map[string]any{"type": "lock.acquire", "task_id": taskID, "team_id": team1ID})
	res = aliceWS.waitType(t, "lock.result")
	if res["ok"] != true {
		t.Fatalf("alice should acquire bob's released lock: %v", res)
	}

	// Ping/pong application heartbeat.
	aliceWS.send(map[string]any{"type": "ping"})
	aliceWS.waitType(t, "pong")
	// Invalid lock target rejected.
	aliceWS.send(map[string]any{"type": "lock.acquire", "task_id": uuid.NewString(), "team_id": team1ID})
	res = aliceWS.waitType(t, "lock.result")
	if res["ok"] != false || res["error"] != "invalid_target" {
		t.Fatalf("expected invalid_target: %v", res)
	}
}

func TestWebSocketHeartbeatTimeoutReleasesLocks(t *testing.T) {
	ts := newStack(t, func(c *config.Config) {
		c.WSHeartbeatInterval = 100 * time.Millisecond
		c.WSHeartbeatTimeout = 400 * time.Millisecond
	})
	anon := newHTTPClient(t)
	admin, _ := ts.devLogin("admin", true)
	alice, _ := ts.devLogin("alice", false)
	ts.activateType(admin, "probe-game", "custom", true)
	gameID, _ := ts.createGame(alice, "Heartbeat", "probe-game", 2, map[string]any{})
	task := ts.addTask(alice, gameID, "Задача", "")
	taskID := task["id"].(string)
	resp := ts.request(alice, "GET", "/api/games/"+gameID+"/teams", nil)
	expectStatus(t, resp, 200, "teams")
	teamID := resp.Body["teams"].([]any)[0].(map[string]any)["id"].(string)

	// autoPing=false: client sends one lock.acquire then goes silent.
	ws := ts.dialWS(alice, gameID, "presenter", "silent-tab", false)
	ws.waitType(t, "hello")
	ws.send(map[string]any{"type": "lock.acquire", "task_id": taskID, "team_id": teamID})
	res := ws.waitType(t, "lock.result")
	if res["ok"] != true {
		t.Fatalf("acquire failed: %v", res)
	}
	gid := uuid.MustParse(gameID)
	if len(ts.svc.Hub.Locks(gid)) != 1 {
		t.Fatalf("expected one lock")
	}
	// Without heartbeats, server closes the connection and releases locks.
	waitUntil(t, 3*time.Second, func() bool { return len(ts.svc.Hub.Locks(gid)) == 0 }, "heartbeat timeout releases lock")
	// Another connection can acquire the lock.
	ws2 := ts.dialWS(alice, gameID, "presenter", "live-tab", true)
	ws2.waitType(t, "hello")
	ws2.send(map[string]any{"type": "lock.acquire", "task_id": taskID, "team_id": teamID})
	res = ws2.waitType(t, "lock.result")
	if res["ok"] != true {
		t.Fatalf("lock should be free after heartbeat timeout: %v", res)
	}
	_ = anon
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("condition not met in %s: %s", timeout, what)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// keep runtime referenced (used in restart test)
var _ = runtime.ErrGameFinished

// ---------- Fake OIDC provider + auth flow ----------

type fakeOIDC struct {
	t        *testing.T
	srv      *httptest.Server
	key      *rsa.PrivateKey
	clientID string
	secret   string
	mu       sync.Mutex
	codes    map[string]fakeAuthCode
}

type fakeAuthCode struct {
	nonce     string
	challenge string
	claims    map[string]any
}

func newFakeOIDC(t *testing.T, clientID, secret string, userClaims map[string]any) *fakeOIDC {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeOIDC{t: t, key: key, clientID: clientID, secret: secret, codes: map[string]fakeAuthCode{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		iss := f.srv.URL
		write := func(v any) { w.Header().Set("Content-Type", "application/json"); _ = json.NewEncoder(w).Encode(v) }
		write(map[string]any{
			"issuer":                                iss,
			"authorization_endpoint":                iss + "/authorize",
			"token_endpoint":                        iss + "/token",
			"jwks_uri":                              iss + "/jwks",
			"userinfo_endpoint":                     iss + "/userinfo",
			"id_token_signing_alg_values_supported": []string{"RS256"},
			"response_types_supported":              []string{"code"},
			"subject_types_supported":               []string{"public"},
			"grant_types_supported":                 []string{"authorization_code"},
			"code_challenge_methods_supported":      []string{"S256"},
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		n := base64.RawURLEncoding.EncodeToString(f.key.PublicKey.N.Bytes())
		e := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(f.key.PublicKey.E)).Bytes())
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]any{{
			"kty": "RSA", "kid": "test-key", "use": "sig", "alg": "RS256", "n": n, "e": e,
		}}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", 400)
			return
		}
		if r.Form.Get("grant_type") != "authorization_code" || r.Form.Get("client_id") != f.clientID || r.Form.Get("client_secret") != f.secret {
			http.Error(w, "bad client", 401)
			return
		}
		code := r.Form.Get("code")
		f.mu.Lock()
		ac, ok := f.codes[code]
		delete(f.codes, code)
		f.mu.Unlock()
		if !ok {
			http.Error(w, "bad code", 400)
			return
		}
		sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
		if base64.RawURLEncoding.EncodeToString(sum[:]) != ac.challenge {
			http.Error(w, "bad pkce", 400)
			return
		}
		claims := map[string]any{
			"iss": f.srv.URL, "sub": ac.claims["sub"], "aud": f.clientID,
			"exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix(),
			"nonce": ac.nonce,
		}
		for k, v := range ac.claims {
			claims[k] = v
		}
		idToken := f.sign(claims)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "fake-access-token", "token_type": "Bearer", "expires_in": 3600, "id_token": idToken,
		})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	// Store user claims template in a package-level way: the authorize call is simulated by test.
	return f
}

func (f *fakeOIDC) sign(claims map[string]any) string {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT","kid":"test-key"}`))
	payloadJSON, err := json.Marshal(claims)
	if err != nil {
		f.t.Fatal(err)
	}
	payload := base64.RawURLEncoding.EncodeToString(payloadJSON)
	signingInput := header + "." + payload
	h := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, f.key, crypto.SHA256, h[:])
	if err != nil {
		f.t.Fatal(err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func (f *fakeOIDC) authorize(authURL string, userClaims map[string]any) (code, state string) {
	f.t.Helper()
	u, err := url.Parse(authURL)
	if err != nil {
		f.t.Fatalf("parse auth url: %v", err)
	}
	q := u.Query()
	if q.Get("client_id") != f.clientID || q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" {
		f.t.Fatalf("unexpected authorize params: %s", authURL)
	}
	if q.Get("redirect_uri") == "" || q.Get("code_challenge") == "" || q.Get("nonce") == "" {
		f.t.Fatalf("missing authorize params: %s", authURL)
	}
	code = "code-" + uuid.NewString()
	f.mu.Lock()
	f.codes[code] = fakeAuthCode{nonce: q.Get("nonce"), challenge: q.Get("code_challenge"), claims: userClaims}
	f.mu.Unlock()
	return code, q.Get("state")
}

func TestOIDCAuthFlow(t *testing.T) {
	fake := newFakeOIDC(t, "mg-client", "mg-secret", nil)
	ts := newStack(t, func(c *config.Config) {
		c.DevAuth = false
		c.OIDCIssuer = fake.srv.URL
		c.OIDCClientID = "mg-client"
		c.OIDCClientSecret = "mg-secret"
		c.OIDCRedirectURL = "http://localhost/api/auth/callback"
		c.AdminGroup = "admins"
	})

	// Dev login is disabled.
	resp := ts.request(newHTTPClient(t), "POST", "/api/auth/dev-login", map[string]any{"username": "x"})
	expectError(t, resp, 403, "dev_auth_disabled", "dev login disabled")

	// Unauthenticated /me reports OIDC enabled.
	jar, _ := cookiejar.New(nil)
	noRedirect := &http.Client{
		Jar:     jar,
		Timeout: 10 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp = ts.request(noRedirect, "GET", "/api/auth/me", nil)
	expectStatus(t, resp, 200, "me anon")
	if resp.Body["authenticated"] != false || resp.Body["oidc_enabled"] != true || resp.Body["dev_auth"] != false {
		t.Fatalf("unexpected anon /me: %s", string(resp.Raw))
	}

	// Start login: redirects to provider with PKCE/nonce/state.
	resp = ts.request(noRedirect, "GET", "/api/auth/login?redirect=/games", nil)
	expectStatus(t, resp, 302, "start login")
	authURL := resp.Header.Get("Location")
	code, state := fake.authorize(authURL, map[string]any{
		"sub": "oidc-user-1", "preferred_username": "mathadmin", "name": "Математик",
		"email": "math@example.org", "groups": []string{"users", "admins"},
	})

	// Invalid state is rejected.
	resp = ts.request(noRedirect, "GET", "/api/auth/callback?code="+code+"&state=wrong-state", nil)
	expectError(t, resp, 400, "invalid_state", "callback bad state")

	// The state was consumed by the failed attempt (DELETE ... RETURNING), so restart login.
	resp = ts.request(noRedirect, "GET", "/api/auth/login?redirect=/game/abc/host", nil)
	expectStatus(t, resp, 302, "start login 2")
	authURL = resp.Header.Get("Location")
	code, state = fake.authorize(authURL, map[string]any{
		"sub": "oidc-user-1", "preferred_username": "mathadmin", "name": "Математик",
		"email": "math@example.org", "groups": []string{"users", "admins"},
	})

	// Valid callback sets HttpOnly session cookie and redirects to requested path.
	resp = ts.request(noRedirect, "GET", "/api/auth/callback?code="+url.QueryEscape(code)+"&state="+url.QueryEscape(state), nil)
	expectStatus(t, resp, 302, "callback ok")
	if loc := resp.Header.Get("Location"); loc != "/game/abc/host" {
		t.Fatalf("unexpected redirect target: %q", loc)
	}
	setCookie := resp.Header.Get("Set-Cookie")
	if !strings.Contains(setCookie, "mg_session=") || !strings.Contains(setCookie, "HttpOnly") || !strings.Contains(setCookie, "SameSite=Lax") {
		t.Fatalf("unexpected session cookie: %q", setCookie)
	}
	// /me now resolves the OIDC user incl. admin group.
	resp = ts.request(noRedirect, "GET", "/api/auth/me", nil)
	expectStatus(t, resp, 200, "me authed")
	if resp.Body["authenticated"] != true || resp.Body["is_admin"] != true {
		t.Fatalf("unexpected /me: %s", string(resp.Raw))
	}
	user := resp.Body["user"].(map[string]any)
	if user["username"] != "mathadmin" || user["display_name"] != "Математик" {
		t.Fatalf("unexpected user: %v", user)
	}
	// Admin group from OIDC claims grants admin API access.
	ts.activateType(noRedirect, "example-game", "universal", true)
	resp = ts.request(noRedirect, "GET", "/api/admin/game-types", nil)
	expectStatus(t, resp, 200, "admin list with oidc session")

	// Logout invalidates session and clears cookie.
	resp = ts.request(noRedirect, "POST", "/api/auth/logout", nil)
	expectStatus(t, resp, 200, "logout")
	// Replay the old raw cookie: session is gone.
	var token string
	for _, part := range strings.Split(setCookie, ";") {
		if strings.HasPrefix(strings.TrimSpace(part), "mg_session=") {
			token = strings.TrimPrefix(strings.TrimSpace(part), "mg_session=")
		}
	}
	if token == "" {
		t.Fatalf("no session token in cookie %q", setCookie)
	}
	oldClient := &http.Client{Timeout: 10 * time.Second}
	resp = ts.request(oldClient, "GET", "/api/auth/me", nil, "Cookie", "mg_session="+token)
	if resp.Body["authenticated"] != false {
		t.Fatalf("old session still valid after logout: %s", string(resp.Raw))
	}
	// Logout via old cookie cannot be used to logout someone else's new sessions? Just verify logout is idempotent.
	resp = ts.request(oldClient, "POST", "/api/auth/logout", nil, "Cookie", "mg_session="+token)
	expectStatus(t, resp, 200, "idempotent logout")
}

func TestDevLoginOriginCheck(t *testing.T) {
	ts := newStack(t)
	c := newHTTPClient(t)
	body := map[string]any{"username": "originuser"}

	// Same-origin mutation (browser sends Origin matching scheme+host+port) is allowed.
	resp := ts.request(c, "POST", "/api/auth/dev-login", body, "Origin", ts.baseURL)
	expectStatus(t, resp, 200, "dev login same origin")

	// Cross-origin mutation is rejected before the handler runs.
	resp = ts.request(newHTTPClient(t), "POST", "/api/auth/dev-login", body, "Origin", "http://evil.example")
	expectError(t, resp, 403, "invalid_origin", "dev login cross origin")

	// Same host but different port is a different origin.
	parsed, _ := url.Parse(ts.baseURL)
	parsed.Host = net.JoinHostPort(parsed.Hostname(), "1")
	resp = ts.request(newHTTPClient(t), "POST", "/api/auth/dev-login", body, "Origin", parsed.String())
	expectError(t, resp, 403, "invalid_origin", "dev login different port")
}
