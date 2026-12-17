package gametypes

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadEmbedded(t *testing.T) {
	reg, err := LoadEmbedded()
	if err != nil {
		t.Fatalf("LoadEmbedded: %v", err)
	}
	tp, ok := reg.Get("example-game")
	if !ok {
		t.Fatalf("example-game not installed; list=%v", reg.List())
	}
	if tp.Manifest.Name == "" || tp.Manifest.Version == "" {
		t.Fatalf("manifest metadata missing: %+v", tp.Manifest)
	}
	entry, mods, err := tp.LuaSources()
	if err != nil {
		t.Fatalf("LuaSources: %v", err)
	}
	if !strings.Contains(entry, "on_create") {
		t.Fatalf("entrypoint does not look like main.lua")
	}
	if _, ok := mods["modules/scoring"]; !ok {
		t.Fatalf("expected modules/scoring in %v", keys(mods))
	}
	if _, ok := mods["modules/rounds"]; !ok {
		t.Fatalf("expected modules/rounds in %v", keys(mods))
	}
	if _, hasMain := mods["main"]; hasMain {
		t.Fatalf("entrypoint must not be included in module map")
	}
}

func keys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

const validManifest = `{
  "id": "test-game",
  "name": "Test",
  "version": "1.0.0",
  "logic": {"runtime": "lua-5.1", "entrypoint": "logic/main.lua"},
  "frontend": {
    "class": "frontend/Class.vue",
    "presenter": "frontend/Presenter.vue",
    "settings": "frontend/Settings.vue",
    "tabs": [
      {"id": "extra", "title": "Extra", "component": "frontend/Extra.vue", "placement": "append"},
      {"id": "scoring", "title": "Оценивание", "component": "frontend/Scoring.vue", "placement": "replace-default", "target": "scoring"},
      {"id": "history", "title": "H", "component": "frontend/History.vue", "placement": "replace-default", "target": "history"},
      {"id": "state", "title": "S", "placement": "remove-default", "target": "state"}
    ]
  },
  "scoring": {"interface": "custom", "quickScores": [1, 2], "allowFailed": false, "defaultTeamCount": 3}
}`

func makeTree(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, f := range []string{"logic/main.lua", "frontend/Class.vue", "frontend/Presenter.vue", "frontend/Settings.vue", "frontend/Extra.vue", "frontend/Scoring.vue", "frontend/History.vue"} {
		p := filepath.Join(dir, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestParseAndValidateValid(t *testing.T) {
	dir := makeTree(t)
	m, err := ParseAndValidate([]byte(validManifest), dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if m.ID != "test-game" || m.Scoring.Interface != "custom" || len(m.Frontend.Tabs) != 4 {
		t.Fatalf("unexpected manifest: %+v", m)
	}
	so := m.ScoringOptions()
	if so.AllowFailed || so.DefaultTeamCount != 3 || len(so.QuickScores) != 2 {
		t.Fatalf("unexpected scoring options: %+v", so)
	}
}

func TestParseAndValidateErrors(t *testing.T) {
	dir := makeTree(t)
	cases := []struct {
		name string
		mod  func(string) string
		want string
	}{
		{"unknown field", func(s string) string {
			return strings.Replace(s, `"version": "1.0.0",`, `"version": "1.0.0", "extra": 1,`, 1)
		}, "unknown field"},
		{"bad id", func(s string) string { return strings.Replace(s, `"test-game"`, `"Test_Game"`, 1) }, "must match"},
		{"bad runtime", func(s string) string { return strings.Replace(s, `lua-5.1`, `lua-5.4`, 1) }, "lua-5.1"},
		{"traversal entrypoint", func(s string) string { return strings.Replace(s, `logic/main.lua`, `logic/../main.lua`, 1) }, "clean relative path"},
		{"entrypoint outside logic", func(s string) string {
			return strings.Replace(s, `"logic/main.lua"`, `"logicx/main.lua"`, 1)
		}, "inside logic/"},
		{"missing file", func(s string) string { return strings.Replace(s, `frontend/Extra.vue`, `frontend/Missing.vue`, 1) }, "does not exist"},
		{"append collides default", func(s string) string { return strings.Replace(s, `"id": "extra"`, `"id": "history"`, 1) }, "collides with a default tab"},
		{"replace id mismatch", func(s string) string {
			return strings.Replace(s, `{"id": "history", "title": "H", "component": "frontend/History.vue", "placement": "replace-default", "target": "history"}`, `{"id": "other", "title": "H", "component": "frontend/History.vue", "placement": "replace-default", "target": "history"}`, 1)
		}, "must equal target"},
		{"remove with component", func(s string) string {
			return strings.Replace(s, `{"id": "state", "title": "S", "placement": "remove-default", "target": "state"}`, `{"id": "state", "title": "S", "component": "frontend/Extra.vue", "placement": "remove-default", "target": "state"}`, 1)
		}, "component must be empty"},
		{"bad placement", func(s string) string { return strings.Replace(s, `"placement": "append"`, `"placement": "prepend"`, 1) }, "placement"},
		{"duplicate tab", func(s string) string {
			return strings.Replace(s, `"tabs": [`, `"tabs": [{"id": "extra", "title": "Dup", "component": "frontend/Extra.vue", "placement": "append"},`, 1)
		}, "duplicated"},
		{"bad scoring", func(s string) string { return strings.Replace(s, `"custom"`, `"magic"`, 1) }, "scoring.interface"},
		{"bad team count", func(s string) string {
			return strings.Replace(s, `"defaultTeamCount": 3`, `"defaultTeamCount": 1000`, 1)
		}, "defaultTeamCount"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseAndValidate([]byte(tc.mod(validManifest)), dir)
			if err == nil {
				t.Fatalf("expected error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not contain %q", err.Error(), tc.want)
			}
		})
	}
}
