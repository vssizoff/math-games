package luaengine

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func testLimits() Limits {
	return Limits{
		Timeout:        500 * time.Millisecond,
		MaxStateBytes:  4096,
		MaxEventBytes:  1024,
		MaxEvents:      3,
		MaxTimers:      3,
		MaxTimerDelay:  time.Hour,
		MaxActionBytes: 1024,
	}
}

const basicEntry = `
local game = {}
function game.on_action(ctx, action)
  if action.type == "set" then
    ctx.state.set(action.value)
    return { ok = true }
  elseif action.type == "fail" then
    ctx.state.set({ changed = true })
    ctx.emit("should.not.persist", {}, "public")
    ctx.fail("бизнес-отказ")
  elseif action.type == "sandbox" then
    return {
      io = io == nil,
      os = os == nil,
      debug = debug == nil,
      package = package == nil,
      dofile = dofile == nil,
      loadstring = loadstring == nil,
      load = load == nil,
      print = print == nil,
      dump = string.dump == nil,
    }
  elseif action.type == "emit" then
    ctx.emit("ev.internal", { a = 1 })
    ctx.emit("ev.public", { a = 2 }, "public")
    ctx.emit("ev.presenters", { a = 3 }, "presenters")
  elseif action.type == "bad_audience" then
    ctx.emit("ev", {}, "world")
  elseif action.type == "settings" then
    ctx.settings.set({ x = 1 })
  elseif action.type == "timer" then
    ctx.timer.after(1.5, "t1", { round = 1 })
    ctx.timer.cancel("t2")
  elseif action.type == "finish" then
    ctx.state.set({ done = true })
    ctx.game.finish()
  elseif action.type == "data" then
    local t = ctx.tasks.list()
    local g = ctx.task_groups.list()
    local tm = ctx.teams.list()
    return {
      now = ctx.time.now(),
      teams = #tm,
      tasks = #t,
      groups = #g,
      first_task = t[1] and t[1].title or "",
      first_group = g[1] and g[1].name or "",
      finished = ctx.game.is_finished(),
    }
  elseif action.type == "many_events" then
    for i = 1, 10 do ctx.emit("ev", { i = i }, "public") end
  elseif action.type == "huge_event" then
    ctx.emit("ev", { s = string.rep("x", 5000) }, "public")
  elseif action.type == "huge_state" then
    ctx.state.set({ s = string.rep("x", 5000) })
  elseif action.type == "cycle" then
    local a = {}
    a.self = a
    ctx.state.set(a)
  elseif action.type == "nan" then
    ctx.state.set({ n = 0/0 })
  elseif action.type == "loop" then
    while true do end
  elseif action.type == "error" then
    error("boom")
  elseif action.type == "noop" then
    local s = ctx.state.get()
    ctx.state.set(s)
  elseif action.type == "return_weird" then
    return { fn = function() end }
  end
end
function game.get_class_view(ctx)
  return { state = ctx.state.get() }
end
return game
`

func newTestEngine(t *testing.T, entry string, modules map[string]string, limits Limits) *Engine {
	t.Helper()
	eng, err := NewEngine(entry, modules, limits)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	t.Cleanup(eng.Close)
	return eng
}

func callAction(t *testing.T, eng *Engine, action map[string]any, opts CallOptions) (*Result, error) {
	t.Helper()
	in := Input{BaseRevision: 1, State: []byte(`{"init":true}`), Settings: []byte(`{}`), Now: time.Unix(1700000000, 0)}
	return eng.Call(context.Background(), "on_action", in, []any{action}, opts)
}

func TestStateToJSONConversion(t *testing.T) {
	cases := []struct {
		name string
		lua  string
		want string
	}{
		{"array", `{1, 2, 3}`, `[1,2,3]`},
		{"empty table is object", `{}`, `{}`},
		{"mixed table is object", `{10, 20, name = "x"}`, `{"1":10,"2":20,"name":"x"}`},
		{"object", `{a = 1, b = {c = true}}`, `{"a":1,"b":{"c":true}}`},
		{"nested array", `{items = {"a", "b"}}`, `{"items":["a","b"]}`},
		{"hole becomes object", `{[1]=1, [3]=3}`, `{"1":1,"3":3}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Build the value inside Lua to exercise conversion of real Lua tables.
			entry := `return { on_action = function(ctx, action)
				ctx.state.set(` + tc.lua + `)
			end }`
			e := newTestEngine(t, entry, nil, testLimits())
			res, err := callAction(t, e, map[string]any{"type": "x"}, CallOptions{})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !res.StateChanged {
				t.Fatalf("expected StateChanged")
			}
			if string(res.State) != tc.want {
				t.Fatalf("state = %s, want %s", res.State, tc.want)
			}
		})
	}
}

func TestStateUnchangedNotFlagged(t *testing.T) {
	eng := newTestEngine(t, basicEntry, nil, testLimits())
	res, err := callAction(t, eng, map[string]any{"type": "noop"}, CallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.StateChanged || res.SettingsChanged || res.FinishedChanged {
		t.Fatalf("expected no changes, got %+v", res)
	}
}

func TestJSONNullBecomesNilInLua(t *testing.T) {
	entry := `return { get_class_view = function(ctx)
		local s = ctx.state.get()
		return { x_is_nil = s.x == nil, flag = s.flag, arr = s.arr }
	end }`
	eng := newTestEngine(t, entry, nil, testLimits())
	in := Input{State: []byte(`{"x":null,"flag":true,"arr":[1,null,"a"]}`), Settings: []byte(`{}`)}
	res, err := eng.Call(context.Background(), "get_class_view", in, nil, CallOptions{View: true})
	if err != nil {
		t.Fatal(err)
	}
	m := res.Value.(map[string]any)
	if m["x_is_nil"] != true || m["flag"] != true {
		t.Fatalf("unexpected view: %#v", m)
	}
	// JSON null inside arrays is represented as nil by conversion; arrays with
	// holes may serialize as objects, so just make sure conversion did not fail.
	if m["arr"] == nil {
		t.Fatalf("expected arr value")
	}
}

func TestConversionErrors(t *testing.T) {
	eng := newTestEngine(t, basicEntry, nil, testLimits())
	for _, action := range []string{"cycle", "nan"} {
		_, err := callAction(t, eng, map[string]any{"type": action}, CallOptions{})
		var te *TechnicalError
		if !errors.As(err, &te) {
			t.Fatalf("%s: expected TechnicalError, got %v", action, err)
		}
	}
	// Invalid return value in action callback is ignored (not fatal).
	res, err := callAction(t, eng, map[string]any{"type": "return_weird"}, CallOptions{})
	if err != nil {
		t.Fatalf("return_weird: %v", err)
	}
	if res.Value != nil {
		t.Fatalf("expected nil Value for invalid return, got %#v", res.Value)
	}
}

func TestSandboxGlobals(t *testing.T) {
	eng := newTestEngine(t, basicEntry, nil, testLimits())
	res, err := callAction(t, eng, map[string]any{"type": "sandbox"}, CallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	m, ok := res.Value.(map[string]any)
	if !ok {
		t.Fatalf("unexpected value %#v", res.Value)
	}
	for k, v := range m {
		if v != true {
			t.Errorf("expected %s to be removed/nil, got %v", k, v)
		}
	}
}

func TestRequirePackageModulesOnly(t *testing.T) {
	entry := `local helper = require("modules.helper")
local other = require("other")
return { on_action = function(ctx, action)
  if action.type == "ok" then
    return { sum = helper.add(2, 3), other = other.value }
  elseif action.type == "escape" then
    require("os")
  elseif action.type == "missing" then
    require("nope")
  elseif action.type == "pollute" then
    helper_polluted = true
  end
end }`
	mods := map[string]string{
		"modules/helper": `return { add = function(a, b) return a + b end }`,
		"other":          `return { value = 42 }`,
	}
	eng := newTestEngine(t, entry, mods, testLimits())
	res, err := callAction(t, eng, map[string]any{"type": "ok"}, CallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	m := res.Value.(map[string]any)
	if m["sum"] != float64(5) || m["other"] != float64(42) {
		t.Fatalf("unexpected require result: %#v", m)
	}
	for _, action := range []string{"escape", "missing"} {
		if _, err := callAction(t, eng, map[string]any{"type": action}, CallOptions{}); err == nil {
			t.Fatalf("%s: expected error", action)
		}
	}
}

func TestCtxFailDiscardsEffects(t *testing.T) {
	eng := newTestEngine(t, basicEntry, nil, testLimits())
	res, err := callAction(t, eng, map[string]any{"type": "fail"}, CallOptions{})
	if res != nil {
		t.Fatalf("expected nil result, got %+v", res)
	}
	var biz *BusinessError
	if !errors.As(err, &biz) {
		t.Fatalf("expected BusinessError, got %T %v", err, err)
	}
	if biz.Message != "бизнес-отказ" {
		t.Fatalf("unexpected message %q", biz.Message)
	}
}

func TestEventsAndAudience(t *testing.T) {
	eng := newTestEngine(t, basicEntry, nil, testLimits())
	res, err := callAction(t, eng, map[string]any{"type": "emit"}, CallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 3 {
		t.Fatalf("expected 3 events, got %d", len(res.Events))
	}
	if res.Events[0].Type != "ev.internal" || res.Events[0].Audience != "internal" {
		t.Errorf("default audience mismatch: %+v", res.Events[0])
	}
	if res.Events[1].Audience != "public" || res.Events[2].Audience != "presenters" {
		t.Errorf("explicit audiences mismatch: %+v", res.Events)
	}
	if _, err := callAction(t, eng, map[string]any{"type": "bad_audience"}, CallOptions{}); err == nil {
		t.Fatal("expected error for invalid audience")
	}
	// Event limit.
	if _, err := callAction(t, eng, map[string]any{"type": "many_events"}, CallOptions{}); err == nil {
		t.Fatal("expected error for too many events")
	} else {
		var te *TechnicalError
		if !errors.As(err, &te) || !strings.Contains(te.Message, "too many events") {
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if _, err := callAction(t, eng, map[string]any{"type": "huge_event"}, CallOptions{}); err == nil {
		t.Fatal("expected error for oversized event")
	}
}

func TestStateLimit(t *testing.T) {
	eng := newTestEngine(t, basicEntry, nil, testLimits())
	_, err := callAction(t, eng, map[string]any{"type": "huge_state"}, CallOptions{})
	var te *TechnicalError
	if !errors.As(err, &te) || !strings.Contains(te.Message, "exceeds limit") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestSettingsSetRestriction(t *testing.T) {
	eng := newTestEngine(t, basicEntry, nil, testLimits())
	if _, err := callAction(t, eng, map[string]any{"type": "settings"}, CallOptions{}); err == nil {
		t.Fatal("expected settings.set to be rejected without AllowSettingsSet")
	}
	res, err := callAction(t, eng, map[string]any{"type": "settings"}, CallOptions{AllowSettingsSet: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.SettingsSet || string(res.Settings) != `{"x":1}` {
		t.Fatalf("unexpected settings result: %+v", res)
	}
}

func TestTimersFinishAndData(t *testing.T) {
	eng := newTestEngine(t, basicEntry, nil, testLimits())
	res, err := callAction(t, eng, map[string]any{"type": "timer"}, CallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Timers) != 2 {
		t.Fatalf("expected 2 timer ops, got %+v", res.Timers)
	}
	if res.Timers[0].Op != TimerOpAfter || res.Timers[0].TimerID != "t1" || res.Timers[0].Delay != 1500*time.Millisecond {
		t.Errorf("unexpected after op: %+v", res.Timers[0])
	}
	if string(res.Timers[0].Data) != `{"round":1}` {
		t.Errorf("unexpected timer data: %s", res.Timers[0].Data)
	}
	if res.Timers[1].Op != TimerOpCancel || res.Timers[1].TimerID != "t2" {
		t.Errorf("unexpected cancel op: %+v", res.Timers[1])
	}

	res, err = callAction(t, eng, map[string]any{"type": "finish"}, CallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.FinishedChanged || !res.Finished {
		t.Fatalf("expected finished change: %+v", res)
	}

	in := Input{
		State:    []byte(`{}`),
		Settings: []byte(`{}`),
		Now:      time.UnixMilli(123456789),
		Teams:    []Team{{ID: "t1", Number: 1, Active: true}, {ID: "t2", Number: 2, Active: false}},
		Tasks:    []Task{{ID: "k1", Title: "Задача 1", GroupID: "g1", Position: 1}},
		Groups:   []Group{{ID: "g1", Name: "Группа", IsDefault: true}},
		Finished: true,
	}
	res, err = eng.Call(context.Background(), "on_action", in, []any{map[string]any{"type": "data"}}, CallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	m := res.Value.(map[string]any)
	if m["now"] != float64(123456789) || m["teams"] != float64(2) || m["tasks"] != float64(1) || m["groups"] != float64(1) {
		t.Fatalf("unexpected data result: %#v", m)
	}
	if m["first_task"] != "Задача 1" || m["first_group"] != "Группа" || m["finished"] != true {
		t.Fatalf("unexpected data result: %#v", m)
	}
}

func TestTimeoutAndLuaError(t *testing.T) {
	limits := testLimits()
	limits.Timeout = 60 * time.Millisecond
	eng := newTestEngine(t, basicEntry, nil, limits)
	_, err := callAction(t, eng, map[string]any{"type": "loop"}, CallOptions{})
	var te *TechnicalError
	if !errors.As(err, &te) {
		t.Fatalf("expected TechnicalError for loop, got %v", err)
	}
	if !te.Timeout {
		t.Fatalf("expected Timeout=true, got %+v", te)
	}

	_, err = callAction(t, eng, map[string]any{"type": "error"}, CallOptions{})
	te = nil
	if !errors.As(err, &te) || te.Timeout {
		t.Fatalf("expected non-timeout TechnicalError, got %v", err)
	}
	if te.Message == "" {
		t.Fatalf("expected diagnostic message")
	}
	// Engine remains usable after errors.
	if _, err := callAction(t, eng, map[string]any{"type": "noop"}, CallOptions{}); err != nil {
		t.Fatalf("engine unusable after error: %v", err)
	}
}

func TestMissingCallbacks(t *testing.T) {
	eng := newTestEngine(t, `return { on_create = function(ctx) ctx.state.set({ok=true}) end }`, nil, testLimits())
	in := Input{State: []byte(`{}`), Settings: []byte(`{}`)}
	if _, err := eng.Call(context.Background(), "on_action", in, nil, CallOptions{}); err == nil {
		t.Fatal("expected error for missing required callback")
	}
	res, err := eng.Call(context.Background(), "on_action", in, nil, CallOptions{Optional: true})
	if err != nil {
		t.Fatalf("optional missing callback should be no-op: %v", err)
	}
	if res.StateChanged {
		t.Fatalf("unexpected state change")
	}
	viewRes, err := eng.Call(context.Background(), "get_class_view", in, nil, CallOptions{View: true, Optional: true})
	if err != nil {
		t.Fatalf("optional missing view callback should be no-op: %v", err)
	}
	if viewRes.Value == nil {
		t.Fatalf("expected empty view map, got nil")
	}
}

func TestViewDiscardsState(t *testing.T) {
	entry := `return {
		on_action = function(ctx) end,
		get_class_view = function(ctx)
			ctx.state.set({ mutated = true })
			ctx.emit("view.event", {}, "public")
			return { view = ctx.state.get().mutated }
		end
	}`
	eng := newTestEngine(t, entry, nil, testLimits())
	in := Input{State: []byte(`{"orig":1}`), Settings: []byte(`{}`)}
	res, err := eng.Call(context.Background(), "get_class_view", in, nil, CallOptions{View: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.StateChanged || len(res.Events) != 0 {
		t.Fatalf("view must not produce effects: %+v", res)
	}
	m := res.Value.(map[string]any)
	if m["view"] != true {
		t.Fatalf("unexpected view: %#v", m)
	}
}

func TestInvalidInputJSON(t *testing.T) {
	eng := newTestEngine(t, basicEntry, nil, testLimits())
	_, err := eng.Call(context.Background(), "on_action", Input{State: []byte(`not-json`), Settings: []byte(`{}`)}, []any{map[string]any{"type": "noop"}}, CallOptions{})
	var te *TechnicalError
	if !errors.As(err, &te) {
		t.Fatalf("expected TechnicalError for invalid state JSON, got %v", err)
	}
}

func TestLuaToJSONDirect(t *testing.T) {
	// Ensure JSON marshaling of returned maps is deterministic and sane.
	entry := `return { on_action = function(ctx, action)
		local list = {}
		for i = 1, 3 do list[i] = i * i end
		ctx.state.set({ list = list, map = { a = "b" }, flag = false, num = 1.5 })
		return { accepted = true }
	end }`
	eng := newTestEngine(t, entry, nil, testLimits())
	res, err := callAction(t, eng, map[string]any{"type": "x"}, CallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(res.State, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["flag"] != false || decoded["num"] != 1.5 || decoded["map"].(map[string]any)["a"] != "b" {
		t.Fatalf("unexpected state: %#v", decoded)
	}
	if res.Value.(map[string]any)["accepted"] != true {
		t.Fatalf("unexpected result: %#v", res.Value)
	}
}
