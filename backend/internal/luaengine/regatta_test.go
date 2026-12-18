package luaengine_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"mathgames/backend/internal/luaengine"
)

type regattaHarness struct {
	t         *testing.T
	eng       *luaengine.Engine
	state     []byte
	settings  []byte
	finished  bool
	now       time.Time
	teams     []luaengine.Team
	groups    []luaengine.Group
	tasks     []luaengine.Task
	attempts  []luaengine.Attempt
	attemptN  int
	timerN    int
	lastTimer []luaengine.TimerOp
}

func regattaLimits() luaengine.Limits {
	return luaengine.Limits{
		Timeout:        2 * time.Second,
		MaxStateBytes:  256 * 1024,
		MaxEventBytes:  64 * 1024,
		MaxEvents:      100,
		MaxTimers:      100,
		MaxTimerDelay:  30 * 24 * time.Hour,
		MaxActionBytes: 64 * 1024,
	}
}

func loadRegattaSources(t *testing.T) (string, map[string]string) {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	root := filepath.Join(filepath.Dir(file), "..", "..", "..")
	logicDir := filepath.Join(root, "game-types", "regatta", "logic")
	entryBytes, err := os.ReadFile(filepath.Join(logicDir, "main.lua"))
	if err != nil {
		t.Fatalf("read regatta main.lua: %v", err)
	}
	modules := map[string]string{}
	err = filepath.Walk(filepath.Join(logicDir, "modules"), func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || !strings.HasSuffix(path, ".lua") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(logicDir, path)
		if err != nil {
			return err
		}
		name := strings.TrimSuffix(filepath.ToSlash(rel), ".lua")
		modules[name] = string(b)
		return nil
	})
	if err != nil {
		t.Fatalf("walk modules: %v", err)
	}
	return string(entryBytes), modules
}

func newRegattaHarness(t *testing.T, teamCount int) *regattaHarness {
	t.Helper()
	entry, modules := loadRegattaSources(t)
	eng, err := luaengine.NewEngine(entry, modules, regattaLimits())
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	t.Cleanup(eng.Close)
	h := &regattaHarness{
		t:        t,
		eng:      eng,
		state:    []byte(`{}`),
		settings: []byte(`{}`),
		now:      time.UnixMilli(1700000000000),
		groups:   []luaengine.Group{{ID: "group-default", Name: "По умолчанию", IsDefault: true}},
	}
	for i := 1; i <= teamCount; i++ {
		h.teams = append(h.teams, luaengine.Team{ID: fmt.Sprintf("team-%d", i), Number: i, Active: true})
	}
	return h
}

func (h *regattaHarness) input() luaengine.Input {
	return luaengine.Input{
		BaseRevision: 1,
		State:        h.state,
		Settings:     h.settings,
		Finished:     h.finished,
		Teams:        h.teams,
		Tasks:        h.tasks,
		Groups:       h.groups,
		Attempts:     h.attempts,
		Now:          h.now,
	}
}

func (h *regattaHarness) call(callback string, args []any, opts luaengine.CallOptions) (*luaengine.Result, error) {
	return h.eng.Call(context.Background(), callback, h.input(), args, opts)
}

func (h *regattaHarness) apply(res *luaengine.Result) {
	if res == nil {
		return
	}
	if res.StateChanged {
		h.state = append([]byte(nil), res.State...)
	}
	if res.SettingsChanged {
		h.settings = append([]byte(nil), res.Settings...)
	}
	if res.FinishedChanged {
		h.finished = res.Finished
	}
	h.lastTimer = res.Timers
}

func (h *regattaHarness) create(settings any) (*luaengine.Result, error) {
	raw, err := json.Marshal(settings)
	if err != nil {
		h.t.Fatal(err)
	}
	h.settings = raw
	res, err := h.eng.Call(context.Background(), "on_create", luaengine.Input{
		State:    []byte(`{}`),
		Settings: raw,
		Teams:    h.teams,
		Groups:   h.groups,
		Now:      h.now,
	}, []any{settings}, luaengine.CallOptions{AllowSettingsSet: true, AllowTaskCreate: true})
	if err != nil {
		return res, err
	}
	h.apply(res)
	for _, tc := range res.TaskCreates {
		h.tasks = append(h.tasks, luaengine.Task{
			ID:       fmt.Sprintf("task-pos-%d", tc.Position),
			Title:    tc.Title,
			GroupID:  tc.GroupID,
			Position: tc.Position,
			MaxScore: tc.MaxScore,
		})
	}
	// Validate state/settings round-trip like the runtime does.
	if _, err := h.call("get_class_view", nil, luaengine.CallOptions{View: true}); err != nil {
		h.t.Fatalf("view after create failed: %v", err)
	}
	return res, nil
}

func (h *regattaHarness) mustCreate(settings any) *luaengine.Result {
	h.t.Helper()
	res, err := h.create(settings)
	if err != nil {
		h.t.Fatalf("on_create: %v", err)
	}
	return res
}

func (h *regattaHarness) action(actionType string, payload map[string]any) (*luaengine.Result, error) {
	action := map[string]any{"type": actionType}
	if payload != nil {
		action["payload"] = payload
	}
	res, err := h.call("on_action", []any{action}, luaengine.CallOptions{})
	if err != nil {
		return nil, err
	}
	h.apply(res)
	return res, nil
}

func (h *regattaHarness) mustAction(actionType string, payload map[string]any) *luaengine.Result {
	h.t.Helper()
	res, err := h.action(actionType, payload)
	if err != nil {
		h.t.Fatalf("%s: %v", actionType, err)
	}
	return res
}

func (h *regattaHarness) view(callback string) map[string]any {
	h.t.Helper()
	res, err := h.call(callback, nil, luaengine.CallOptions{View: true})
	if err != nil {
		h.t.Fatalf("%s: %v", callback, err)
	}
	m, ok := res.Value.(map[string]any)
	if !ok {
		h.t.Fatalf("%s view is not object: %#v", callback, res.Value)
	}
	return m
}

func (h *regattaHarness) taskByLabel(label string) luaengine.Task {
	for _, task := range h.tasks {
		if task.Title == label {
			return task
		}
	}
	h.t.Fatalf("task %s not found", label)
	return luaengine.Task{}
}

func (h *regattaHarness) onAttempt(teamNumber int, label string, score float64, outcome string) (*luaengine.Result, error) {
	task := h.taskByLabel(label)
	teamID := fmt.Sprintf("team-%d", teamNumber)
	arg := map[string]any{
		"id":          fmt.Sprintf("attempt-%d", h.attemptN+1),
		"team_id":     teamID,
		"team_number": teamNumber,
		"task_id":     task.ID,
		"score":       score,
		"outcome":     outcome,
	}
	res, err := h.call("on_attempt", []any{arg}, luaengine.CallOptions{})
	if err != nil {
		return nil, err
	}
	h.apply(res)
	if outcome == "scored" {
		h.attemptN++
		h.attempts = append(h.attempts, luaengine.Attempt{
			Seq:         int64(h.attemptN),
			ID:          fmt.Sprintf("attempt-%d", h.attemptN),
			TeamID:      teamID,
			TaskID:      task.ID,
			Score:       score,
			Outcome:     outcome,
			CreatedAtMs: h.now.UnixMilli(),
		})
	}
	return res, nil
}

func (h *regattaHarness) mustAttempt(teamNumber int, label string, score float64) string {
	h.t.Helper()
	res, err := h.onAttempt(teamNumber, label, score, "scored")
	if err != nil {
		h.t.Fatalf("attempt %d %s %v: %v", teamNumber, label, score, err)
	}
	if len(res.Events) == 0 {
		h.t.Fatalf("expected score event")
	}
	return h.attempts[len(h.attempts)-1].ID
}

func (h *regattaHarness) cancelAttempt(attemptID string) (*luaengine.Result, error) {
	var target *luaengine.Attempt
	for i := range h.attempts {
		if h.attempts[i].ID == attemptID {
			target = &h.attempts[i]
			break
		}
	}
	if target == nil {
		h.t.Fatalf("attempt %s not found", attemptID)
	}
	arg := map[string]any{
		"id":              target.ID,
		"team_id":         target.TeamID,
		"task_id":         target.TaskID,
		"score":           target.Score,
		"outcome":         target.Outcome,
		"cancelled_at_ms": h.now.UnixMilli(),
	}
	res, err := h.call("on_attempt_cancelled", []any{arg}, luaengine.CallOptions{})
	if err != nil {
		return nil, err
	}
	h.apply(res)
	filtered := h.attempts[:0]
	for _, a := range h.attempts {
		if a.ID != attemptID {
			filtered = append(filtered, a)
		}
	}
	h.attempts = filtered
	return res, nil
}

func (h *regattaHarness) fireTimer(timerID string, data map[string]any) (*luaengine.Result, error) {
	res, err := h.call("on_timer", []any{timerID, data}, luaengine.CallOptions{})
	if err != nil {
		return nil, err
	}
	h.apply(res)
	return res, nil
}

func (h *regattaHarness) timerAfter() luaengine.TimerOp {
	for i := len(h.lastTimer) - 1; i >= 0; i-- {
		if h.lastTimer[i].Op == luaengine.TimerOpAfter {
			return h.lastTimer[i]
		}
	}
	h.t.Fatalf("no timer.after op in %#v", h.lastTimer)
	return luaengine.TimerOp{}
}

func timerData(t *testing.T, op luaengine.TimerOp) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(op.Data, &m); err != nil {
		t.Fatalf("timer data: %v", err)
	}
	return m
}

func num(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	case int64:
		return float64(n)
	default:
		return 0
	}
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func asList(v any) []any {
	l, _ := v.([]any)
	return l
}

func expectBizError(t *testing.T, err error, contains string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected business error containing %q, got nil", contains)
	}
	var biz *luaengine.BusinessError
	if !errors.As(err, &biz) {
		t.Fatalf("expected BusinessError, got %T: %v", err, err)
	}
	if contains != "" && !strings.Contains(biz.Message, contains) {
		t.Fatalf("business error %q does not contain %q", biz.Message, contains)
	}
}

func findPublishedRound(view map[string]any, number int) map[string]any {
	for _, raw := range asList(view["published_rounds"]) {
		r := asMap(raw)
		if int(num(r["number"])) == number && r != nil {
			return r
		}
	}
	return nil
}

func findTeam(view map[string]any, teamNumber int) map[string]any {
	for _, raw := range asList(view["teams"]) {
		tm := asMap(raw)
		if int(num(tm["team_number"])) == teamNumber && tm != nil {
			return tm
		}
	}
	return nil
}

func findTaskResult(round map[string]any, label string) map[string]any {
	for _, raw := range asList(round["tasks"]) {
		task := asMap(raw)
		if str(task["label"]) == label && task != nil {
			return task
		}
	}
	return nil
}

func teamScore(task map[string]any, teamID string) float64 {
	for _, raw := range asList(task["results"]) {
		row := asMap(raw)
		if str(row["team_id"]) == teamID {
			return num(row["score"])
		}
	}
	return 0
}

func TestRegattaCreateDefaultAndCustomSettings(t *testing.T) {
	h := newRegattaHarness(t, 2)
	res := h.mustCreate(map[string]any{})
	if len(res.TaskCreates) != 12 {
		t.Fatalf("expected 12 provisioned tasks, got %d", len(res.TaskCreates))
	}
	wantLabels := []string{"А1", "Г1", "Л1", "А2", "Г2", "Л2", "А3", "Г3", "Л3", "А4", "Г4", "Л4"}
	wantDurations := []float64{600, 900, 1200, 900}
	if len(h.tasks) != 12 {
		t.Fatalf("tasks = %d", len(h.tasks))
	}
	for i, task := range h.tasks {
		if task.Title != wantLabels[i] {
			t.Errorf("task[%d] title = %q, want %q", i, task.Title, wantLabels[i])
		}
		if task.Position != i {
			t.Errorf("task[%d] position = %d", i, task.Position)
		}
		if task.MaxScore != 10 {
			t.Errorf("task[%d] max_score = %d", i, task.MaxScore)
		}
	}
	var settings map[string]any
	if err := json.Unmarshal(h.settings, &settings); err != nil {
		t.Fatalf("settings JSON: %v", err)
	}
	if int(num(settings["round_count"])) != 4 || int(num(settings["schema_version"])) != 1 {
		t.Fatalf("normalized settings = %#v", settings)
	}
	rounds := asList(settings["rounds"])
	if len(rounds) != 4 {
		t.Fatalf("settings rounds = %d", len(rounds))
	}
	for i, raw := range rounds {
		r := asMap(raw)
		if num(r["duration_seconds"]) != wantDurations[i] {
			t.Errorf("round %d duration = %v, want %v", i+1, r["duration_seconds"], wantDurations[i])
		}
	}
	var state map[string]any
	if err := json.Unmarshal(h.state, &state); err != nil {
		t.Fatalf("state JSON: %v", err)
	}
	if int(num(state["schema_version"])) != 1 || str(state["phase"]) != "waiting" || int(num(state["current_round"])) != 0 {
		t.Fatalf("initial state = %#v", state)
	}
	stateRounds := asList(state["rounds"])
	if len(stateRounds) != 4 {
		t.Fatalf("state rounds = %d", len(stateRounds))
	}
	for i, raw := range stateRounds {
		r := asMap(raw)
		if str(r["status"]) != "waiting" || r["published"] != false {
			t.Errorf("round %d initial status = %#v", i+1, r)
		}
	}
	view := h.view("get_class_view")
	if str(view["phase"]) != "waiting" || len(asList(view["published_rounds"])) != 0 {
		t.Fatalf("initial view = %#v", view)
	}
	tasks := asList(view["tasks"])
	if len(tasks) != 12 || str(asMap(tasks[0])["label"]) != "А1" || str(asMap(tasks[0])["title"]) != "А1" {
		t.Fatalf("view tasks = %#v", tasks)
	}

	// Custom rounds and per-task max scores.
	custom := map[string]any{
		"round_count": 2,
		"rounds": []any{
			map[string]any{"duration_minutes": 2, "max_scores": map[string]any{"a": 3, "g": 4, "l": 5}},
			map[string]any{"duration_seconds": 120, "max_scores": map[string]any{"a": 1, "g": 2, "l": 0}},
		},
	}
	h2 := newRegattaHarness(t, 1)
	res2 := h2.mustCreate(custom)
	if len(res2.TaskCreates) != 6 {
		t.Fatalf("custom tasks = %d", len(res2.TaskCreates))
	}
	wantMax := []int{3, 4, 5, 1, 2, 0}
	for i, task := range h2.tasks {
		if task.MaxScore != wantMax[i] {
			t.Errorf("custom task %d max = %d, want %d", i, task.MaxScore, wantMax[i])
		}
	}
	var settings2 map[string]any
	_ = json.Unmarshal(h2.settings, &settings2)
	if num(asMap(asList(settings2["rounds"])[0])["duration_seconds"]) != 120 {
		t.Fatalf("duration_minutes was not normalized: %s", h2.settings)
	}
}

func TestRegattaInvalidSettingsRejected(t *testing.T) {
	cases := []struct {
		name     string
		settings map[string]any
	}{
		{"zero rounds", map[string]any{"round_count": 0, "rounds": []any{}}},
		{"too many rounds", map[string]any{"round_count": 13}},
		{"string rounds", map[string]any{"round_count": "4"}},
		{"rounds mismatch", map[string]any{"round_count": 2, "rounds": []any{map[string]any{"duration_seconds": 60}}}},
		{"zero duration", map[string]any{"round_count": 1, "rounds": []any{map[string]any{"duration_seconds": 0}}}},
		{"negative max", map[string]any{"round_count": 1, "rounds": []any{map[string]any{"duration_seconds": 60, "max_scores": map[string]any{"a": -1}}}}},
		{"fractional max", map[string]any{"round_count": 1, "rounds": []any{map[string]any{"duration_seconds": 60, "max_scores": map[string]any{"a": 1.5}}}}},
		{"wrong version", map[string]any{"schema_version": 99, "round_count": 1, "rounds": []any{map[string]any{"duration_seconds": 60}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newRegattaHarness(t, 1)
			_, err := h.create(tc.settings)
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			if len(h.tasks) != 0 {
				t.Fatalf("tasks must not be created on invalid settings")
			}
		})
	}
}

func TestRegattaLifecyclePauseResumeExtendPublish(t *testing.T) {
	h := newRegattaHarness(t, 2)
	h.mustCreate(map[string]any{
		"round_count": 2,
		"rounds": []any{
			map[string]any{"duration_seconds": 60},
			map[string]any{"duration_seconds": 90},
		},
	})

	// Start round 1.
	res := h.mustAction("round.start", map[string]any{"round": 1})
	if len(res.Events) != 1 || res.Events[0].Type != "round.started" || res.Events[0].Audience != "public" {
		t.Fatalf("start events = %#v", res.Events)
	}
	op := h.timerAfter()
	data := timerData(t, op)
	if str(op.TimerID) != "round_timer" || int(num(data["round"])) != 1 || int(num(data["timer_revision"])) != 1 {
		t.Fatalf("start timer op = %#v data=%#v", op, data)
	}
	if op.Delay != 60*time.Second {
		t.Fatalf("start timer delay = %v", op.Delay)
	}
	if _, err := h.action("round.start", map[string]any{"round": 1}); err == nil {
		t.Fatal("repeat start must fail")
	}

	// Pause after 5 seconds; remaining is preserved, timer cancelled.
	h.now = h.now.Add(5 * time.Second)
	res = h.mustAction("round.pause", nil)
	if len(res.Timers) != 1 || res.Timers[0].Op != luaengine.TimerOpCancel {
		t.Fatalf("pause timers = %#v", res.Timers)
	}
	view := h.view("get_class_view")
	round := asMap(view["round"])
	if str(round["status"]) != "paused" || num(round["remaining_ms"]) != 55000 {
		t.Fatalf("paused round view = %#v", round)
	}
	// Stale timer firing while paused is ignored.
	beforeState := string(h.state)
	stale, err := h.fireTimer("round_timer", data)
	if err != nil {
		t.Fatal(err)
	}
	if len(stale.Events) != 0 || string(h.state) != beforeState {
		t.Fatalf("stale timer changed paused state")
	}
	// Resume continues saved remaining.
	h.now = h.now.Add(10 * time.Second)
	res = h.mustAction("round.resume", nil)
	op = h.timerAfter()
	if op.Delay != 55*time.Second {
		t.Fatalf("resume delay = %v, want 55s", op.Delay)
	}
	resumedData := timerData(t, op)
	if int(num(resumedData["timer_revision"])) != 3 {
		t.Fatalf("resume timer revision = %v", resumedData["timer_revision"])
	}

	// Extend running by 2 minutes: deadline and added time grow, timer re-armed.
	oldDeadline := num(asMap(h.view("get_class_view")["round"])["deadline_ms"])
	h.mustAction("round.extend", map[string]any{"minutes": 2})
	round = asMap(h.view("get_class_view")["round"])
	if num(round["deadline_ms"]) != oldDeadline+120000 || num(round["added_seconds"]) != 120 {
		t.Fatalf("extended round = %#v", round)
	}
	if h.timerAfter().Delay != (55+120)*time.Second {
		t.Fatalf("extend timer delay = %v", h.timerAfter().Delay)
	}
	// Invalid extend values rejected.
	for _, bad := range []any{0, -1, 1.5, "5", nil} {
		_, err := h.action("round.extend", map[string]any{"minutes": bad})
		if err == nil {
			t.Fatalf("extend minutes %#v must fail", bad)
		}
	}

	// Timer expiry switches to checking, cancels timer, emits public event, never auto-publishes.
	h.now = h.now.Add(200 * time.Second)
	expireData := timerData(t, h.timerAfter())
	res, err = h.fireTimer("round_timer", expireData)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 1 || res.Events[0].Type != "round.time_expired" || res.Events[0].Audience != "public" {
		t.Fatalf("expire events = %#v", res.Events)
	}
	view = h.view("get_class_view")
	if str(asMap(view["round"])["status"]) != "checking" || len(asList(view["published_rounds"])) != 0 {
		t.Fatalf("after expiry view = %#v", view)
	}
	// Stale timer ignored.
	beforeState = string(h.state)
	if _, err = h.fireTimer("round_timer", expireData); err != nil {
		t.Fatal(err)
	}
	if string(h.state) != beforeState {
		t.Fatal("repeated timer changed state")
	}
	// Round can't start next before publish.
	if _, err := h.action("round.next", map[string]any{"round": 2}); err == nil {
		t.Fatal("next before publish must fail")
	}
	if _, err := h.action("round.start", map[string]any{"round": 2}); err == nil {
		t.Fatal("start before publish must fail")
	}
	if _, err := h.action("round.extend", map[string]any{"minutes": 1}); err != nil {
		t.Fatalf("extend in checking must be allowed: %v", err)
	}
	// Extend from checking put the round back to running.
	view = h.view("get_class_view")
	if str(asMap(view["round"])["status"]) != "running" {
		t.Fatalf("extend from checking must resume round: %#v", view["round"])
	}
	// Early finish (manual) -> checking, timer cancelled, no auto-publish.
	res = h.mustAction("round.finish", nil)
	if res.Events[0].Type != "round.checking" || res.Events[0].Audience != "public" {
		t.Fatalf("finish events = %#v", res.Events)
	}
	if len(res.Timers) != 1 || res.Timers[0].Op != luaengine.TimerOpCancel {
		t.Fatalf("finish timers = %#v", res.Timers)
	}
	// Scoring in checking preserves score across extend/finish.
	h.mustAttempt(1, "А1", 4)
	// Extending from checking resumes round with new time.
	h.mustAction("round.extend", map[string]any{"minutes": 1})
	view = h.view("get_class_view")
	round = asMap(view["round"])
	if str(round["status"]) != "running" || num(round["deadline_ms"]) != float64(h.now.UnixMilli()+60000) {
		t.Fatalf("extend from checking round = %#v", round)
	}
	if _, err := h.action("round.finish", nil); err != nil {
		t.Fatalf("finish running round: %v", err)
	}
	if _, err := h.action("round.finish", nil); err == nil {
		t.Fatal("finish in checking must fail")
	}
	// Publish only from checking, explicit action.
	res = h.mustAction("round.publish_results", map[string]any{"round": 1})
	if res.Events[0].Type != "round.published" || res.Events[0].Audience != "public" {
		t.Fatalf("publish events = %#v", res.Events)
	}
	if res.FinishedChanged {
		t.Fatal("game must not finish after round 1 of 2")
	}
	view = h.view("get_class_view")
	pub := findPublishedRound(view, 1)
	if pub == nil {
		t.Fatalf("published round missing: %#v", view)
	}
	if num(teamScore(findTaskResult(pub, "А1"), "team-1")) != 4 {
		t.Fatalf("score preserved across extend/finish = %#v", pub)
	}
	// Extend forbidden after publish.
	if _, err := h.action("round.extend", map[string]any{"minutes": 1}); err == nil {
		t.Fatal("extend after publish must fail")
	}
	if _, err := h.action("round.publish_results", nil); err == nil {
		t.Fatal("repeat publish must fail")
	}
	// Next round can start only after publish.
	res = h.mustAction("round.next", map[string]any{"round": 2})
	if len(res.Events) != 1 || res.Events[0].Type != "round.started" {
		t.Fatalf("next events = %#v", res.Events)
	}
	view = h.view("get_class_view")
	if int(num(view["current_round"])) != 2 || str(asMap(view["round"])["status"]) != "running" {
		t.Fatalf("round 2 view = %#v", view)
	}
	// Old round 1 timer firing is stale and ignored.
	beforeState = string(h.state)
	if _, err = h.fireTimer("round_timer", expireData); err != nil {
		t.Fatal(err)
	}
	if string(h.state) != beforeState {
		t.Fatal("old round timer changed new round state")
	}
	// Finishing game externally stops timers.
	res, err = h.call("on_core_event", []any{map[string]any{"type": "game.finished", "data": map[string]any{}}}, luaengine.CallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Timers) == 0 || res.Timers[0].Op != luaengine.TimerOpCancel {
		t.Fatalf("core game.finished must cancel timer: %#v", res.Timers)
	}
}

func TestRegattaTimerExpiryAndRestore(t *testing.T) {
	makeStarted := func(t *testing.T) (*regattaHarness, map[string]any) {
		h := newRegattaHarness(t, 1)
		h.mustCreate(map[string]any{
			"round_count": 2,
			"rounds": []any{
				map[string]any{"duration_seconds": 30},
				map[string]any{"duration_seconds": 40},
			},
		})
		h.mustAction("round.start", map[string]any{"round": 1})
		return h, timerData(t, h.timerAfter())
	}

	t.Run("active round restore re-arms remaining timer", func(t *testing.T) {
		h, _ := makeStarted(t)
		h.now = h.now.Add(10 * time.Second)
		res, err := h.call("on_restore", nil, luaengine.CallOptions{})
		if err != nil {
			t.Fatal(err)
		}
		h.apply(res)
		op := h.timerAfter()
		if op.TimerID != "round_timer" || op.Delay != 20*time.Second {
			t.Fatalf("restored timer = %#v", op)
		}
		if str(asMap(h.view("get_class_view")["round"])["status"]) != "running" {
			t.Fatal("round must stay running after restore")
		}
	})

	t.Run("paused round restore keeps remainder without timer", func(t *testing.T) {
		h, _ := makeStarted(t)
		h.now = h.now.Add(5 * time.Second)
		h.mustAction("round.pause", nil)
		stateBefore := string(h.state)
		res, err := h.call("on_restore", nil, luaengine.CallOptions{})
		if err != nil {
			t.Fatal(err)
		}
		h.apply(res)
		for _, op := range res.Timers {
			if op.Op == luaengine.TimerOpAfter {
				t.Fatalf("paused restore must not schedule timer: %#v", res.Timers)
			}
		}
		if string(h.state) != stateBefore {
			t.Fatal("paused state changed during restore")
		}
		round := asMap(h.view("get_class_view")["round"])
		if str(round["status"]) != "paused" || num(round["remaining_ms"]) != 25000 {
			t.Fatalf("restored pause = %#v", round)
		}
	})

	t.Run("expired running round restore becomes checking", func(t *testing.T) {
		h, _ := makeStarted(t)
		h.now = h.now.Add(31 * time.Second)
		res, err := h.call("on_restore", nil, luaengine.CallOptions{})
		if err != nil {
			t.Fatal(err)
		}
		h.apply(res)
		if len(res.Events) == 0 || res.Events[0].Type != "round.time_expired" {
			t.Fatalf("expired restore events = %#v", res.Events)
		}
		if str(asMap(h.view("get_class_view")["round"])["status"]) != "checking" {
			t.Fatal("expired restore must set checking")
		}
	})

	t.Run("published rounds never restart and last publish does not finish game", func(t *testing.T) {
		h := newRegattaHarness(t, 1)
		h.mustCreate(map[string]any{
			"round_count": 1,
			"rounds":      []any{map[string]any{"duration_seconds": 30}},
		})
		h.mustAction("round.start", nil)
		h.now = h.now.Add(31 * time.Second)
		h.mustAction("round.finish", nil)
		h.mustAction("round.publish_results", nil)
		if h.finished {
			t.Fatal("last publish must not finish game")
		}
		view := h.view("get_class_view")
		if view["finished"] != false || str(view["phase"]) != "playing" || view["all_published"] != true || len(asList(view["published_rounds"])) != 1 {
			t.Fatalf("view after last publish = %#v", view)
		}
		res, err := h.call("on_restore", nil, luaengine.CallOptions{})
		if err != nil {
			t.Fatal(err)
		}
		h.apply(res)
		for _, op := range res.Timers {
			if op.Op == luaengine.TimerOpAfter {
				t.Fatalf("published restore must not schedule timer")
			}
		}
		// Separate core finish sets phase finished; restore never restarts timer.
		h.finished = true
		res, err = h.call("on_core_event", []any{map[string]any{"type": "game.finished", "data": map[string]any{}}}, luaengine.CallOptions{})
		if err != nil {
			t.Fatal(err)
		}
		h.apply(res)
		res, err = h.call("on_restore", nil, luaengine.CallOptions{})
		if err != nil {
			t.Fatal(err)
		}
		h.apply(res)
		for _, op := range res.Timers {
			if op.Op == luaengine.TimerOpAfter {
				t.Fatalf("finished restore must not schedule timer")
			}
		}
		view = h.view("get_class_view")
		if view["finished"] != true || str(view["phase"]) != "finished" || len(asList(view["published_rounds"])) != 1 {
			t.Fatalf("finished restore view = %#v", view)
		}
	})

	t.Run("checking restore stays checking without timer", func(t *testing.T) {
		h, _ := makeStarted(t)
		h.mustAction("round.finish", nil)
		res, err := h.call("on_restore", nil, luaengine.CallOptions{})
		if err != nil {
			t.Fatal(err)
		}
		h.apply(res)
		for _, op := range res.Timers {
			if op.Op == luaengine.TimerOpAfter {
				t.Fatalf("checking restore must not schedule timer")
			}
		}
		if str(asMap(h.view("get_class_view")["round"])["status"]) != "checking" {
			t.Fatal("checking restore changed status")
		}
	})
}

func TestRegattaAttemptsResultsStatsSortingAndPlaces(t *testing.T) {
	h := newRegattaHarness(t, 4)
	h.mustCreate(map[string]any{
		"round_count": 2,
		"rounds": []any{
			map[string]any{"duration_seconds": 60, "max_scores": map[string]any{"a": 10, "g": 10, "l": 10}},
			map[string]any{"duration_seconds": 60, "max_scores": map[string]any{"a": 10, "g": 10, "l": 10}},
		},
	})
	// Scoring is not allowed before start or while running.
	if _, err := h.onAttempt(1, "А1", 5, "scored"); err == nil {
		t.Fatal("attempt before start must fail")
	}
	h.mustAction("round.start", nil)
	if _, err := h.onAttempt(1, "А1", 5, "scored"); err == nil {
		t.Fatal("attempt while running must fail")
	}
	// Failed attempts are not supported in regatta.
	h.mustAction("round.finish", nil)
	if _, err := h.onAttempt(1, "А1", 5, "failed"); err == nil {
		t.Fatal("failed attempt must fail")
	}
	// Out-of-range/fractional scores rejected.
	for _, bad := range []float64{-1, 11, 4.5} {
		if _, err := h.onAttempt(1, "А1", bad, "scored"); err == nil {
			t.Fatalf("score %v must fail", bad)
		}
	}

	// Last non-cancelled attempt wins; cancelling restores previous.
	h.mustAttempt(1, "А1", 5)
	h.mustAttempt(1, "А1", 3)
	// Attempts not reflected in public/class view before publish.
	view := h.view("get_class_view")
	if len(asList(view["published_rounds"])) != 0 {
		t.Fatal("unpublished round leaked into public view")
	}
	// Score is not stored in plugin_state: only control fields + revision counter.
	var st map[string]any
	_ = json.Unmarshal(h.state, &st)
	if _, ok := st["scores"]; ok {
		t.Fatal("plugin_state must not contain scores")
	}
	// Publish round 1 -> scores visible, last attempt 3.
	h.mustAction("round.publish_results", nil)
	view = h.view("get_class_view")
	pub := findPublishedRound(view, 1)
	taskA1 := findTaskResult(pub, "А1")
	if got := teamScore(taskA1, "team-1"); got != 3 {
		t.Fatalf("last attempt score = %v, want 3", got)
	}
	// Cancel last attempt -> previous non-cancelled 5 restored.
	latestID := h.attempts[len(h.attempts)-1].ID
	res, err := h.cancelAttempt(latestID)
	if err != nil {
		t.Fatalf("cancel attempt: %v", err)
	}
	if len(res.Events) == 0 || res.Events[0].Audience != "public" {
		t.Fatalf("published round score event must be public: %#v", res.Events)
	}
	// Score change after publish updates view immediately.
	view = h.view("get_class_view")
	pub = findPublishedRound(view, 1)
	if got := teamScore(findTaskResult(pub, "А1"), "team-1"); got != 5 {
		t.Fatalf("score after cancel = %v, want 5", got)
	}
	if got := teamScore(findTaskResult(pub, "А1"), "team-2"); got != 0 {
		t.Fatalf("unscored team score = %v, want 0", got)
	}
	// Stats: team1 has 5 (>0, not full); team2 gets 10 (full) on same task -> solved 2, full 1.
	h.mustAttempt(2, "А1", 10)
	// Another task with zero attempt -> solved/full zero.
	h.mustAttempt(3, "Г1", 0)
	view = h.view("get_class_view")
	pub = findPublishedRound(view, 1)
	taskA1 = findTaskResult(pub, "А1")
	if num(taskA1["solved"]) != 2 || num(taskA1["full_score"]) != 1 {
		t.Fatalf("A1 stats solved=%v full=%v", taskA1["solved"], taskA1["full_score"])
	}
	taskG1 := findTaskResult(pub, "Г1")
	if num(taskG1["solved"]) != 0 || num(taskG1["full_score"]) != 0 {
		t.Fatalf("G1 stats solved=%v full=%v", taskG1["solved"], taskG1["full_score"])
	}

	// Team 1 also scores in round 2 after starting round 2; test re-score after publish & sorting/places.
	h.mustAction("round.next", nil)
	// While running round 2, previous published round still editable and updates view.
	if _, err := h.onAttempt(1, "А1", 7, "scored"); err != nil {
		t.Fatalf("score change of published round while next runs: %v", err)
	}
	view = h.view("get_class_view")
	pub = findPublishedRound(view, 1)
	if got := teamScore(findTaskResult(pub, "А1"), "team-1"); got != 7 {
		t.Fatalf("post-publish score update = %v, want 7", got)
	}
	h.mustAction("round.finish", nil)
	// Round 2 scores to make final totals: team1 10, team2 10 (tie, team 1 sorts first), team3 8, team4 5.
	h.mustAttempt(1, "А2", 3)    // total team1 = 7+3=10
	h.mustAttempt(2, "А2", 10)   // team2 = 10+10=20
	h.mustAttempt(3, "А2", 8)    // team3 = 0+8=8
	h.mustAttempt(4, "А2", 5)    // team4 = 0+5=5
	h.view("get_presenter_view") // ensure presenter view ok
	h.mustAction("round.publish_results", nil)
	if h.finished {
		t.Fatal("publishing last round must not finish the game")
	}
	view = h.view("get_class_view")
	if view["finished"] != false || view["phase"] != "playing" || view["all_published"] != true {
		t.Fatalf("final view flags = %#v", view)
	}
	// Latest published round first in view; task order A,G,L.
	pubs := asList(view["published_rounds"])
	if len(pubs) != 2 || num(asMap(pubs[0])["number"]) != 2 || num(asMap(pubs[1])["number"]) != 1 {
		t.Fatalf("published rounds order = %#v", pubs)
	}
	tasksR2 := asList(asMap(pubs[0])["tasks"])
	if len(tasksR2) != 3 || str(asMap(tasksR2[0])["label"]) != "А2" || str(asMap(tasksR2[1])["label"]) != "Г2" || str(asMap(tasksR2[2])["label"]) != "Л2" {
		t.Fatalf("round 2 task order = %#v", tasksR2)
	}
	// Sorted by total desc; ties by team number asc.
	teams := asList(view["teams"])
	wantOrder := []int{2, 1, 3, 4}
	wantTotals := []float64{20, 10, 8, 5}
	for i, raw := range teams {
		tm := asMap(raw)
		if int(num(tm["team_number"])) != wantOrder[i] || num(tm["total"]) != wantTotals[i] {
			t.Errorf("team order[%d] = number %v total %v, want %d/%v", i, tm["team_number"], tm["total"], wantOrder[i], wantTotals[i])
		}
	}
	// Final places 1,2,3,4.
	places := asList(view["final_places"])
	wantPlaces := map[int]int{2: 1, 1: 2, 3: 3, 4: 4}
	for _, raw := range places {
		p := asMap(raw)
		n := int(num(p["team_number"]))
		if int(num(p["place"])) != wantPlaces[n] {
			t.Errorf("team %d place = %v, want %d", n, p["place"], wantPlaces[n])
		}
	}
	// Game stays active after the last publish, so scores remain editable.
	lateID := h.mustAttempt(1, "А2", 5)
	view = h.view("get_class_view")
	if got := num(findTeam(view, 1)["total"]); got != 12 {
		t.Fatalf("post-last-publish score edit total = %v, want 12", got)
	}
	if _, err := h.cancelAttempt(lateID); err != nil {
		t.Fatalf("cancel post-last-publish attempt: %v", err)
	}
	view = h.view("get_class_view")
	if got := num(findTeam(view, 1)["total"]); got != 10 {
		t.Fatalf("cancelled post-last-publish attempt total = %v, want 10", got)
	}
	// Separate core finish closes the game and keeps the final table.
	h.finished = true
	finishRes, err := h.call("on_core_event", []any{map[string]any{"type": "game.finished", "data": map[string]any{}}}, luaengine.CallOptions{})
	if err != nil {
		t.Fatalf("core game.finished: %v", err)
	}
	h.apply(finishRes)
	view = h.view("get_class_view")
	if view["finished"] != true || view["phase"] != "finished" {
		t.Fatalf("view after core finish = %#v", view)
	}
	// Finished game rejects actions, attempts and cancellations.
	if _, err := h.action("round.start", nil); err == nil {
		t.Fatal("action after finish must fail")
	}
	if _, err := h.onAttempt(1, "А2", 9, "scored"); err == nil {
		t.Fatal("attempt after finish must fail")
	}
	// Public view still exposes final table after finish.
	view = h.view("get_class_view")
	if len(asList(view["published_rounds"])) != 2 || len(asList(view["final_places"])) != 4 {
		t.Fatalf("final table missing after finish")
	}
}

func TestRegattaTiePlacesSkipAndSharedPrize(t *testing.T) {
	h := newRegattaHarness(t, 4)
	h.mustCreate(map[string]any{
		"round_count": 1,
		"rounds":      []any{map[string]any{"duration_seconds": 60, "max_scores": map[string]any{"a": 10, "g": 10, "l": 10}}},
	})
	h.mustAction("round.start", nil)
	h.mustAction("round.finish", nil)
	// Totals: team1=10, team2=10, team3=8, team4=5 -> places 1,1,3,4.
	h.mustAttempt(1, "А1", 10)
	h.mustAttempt(2, "А1", 10)
	h.mustAttempt(3, "А1", 8)
	h.mustAttempt(4, "А1", 5)
	h.mustAction("round.publish_results", nil)
	view := h.view("get_class_view")
	want := map[int]int{1: 1, 2: 1, 3: 3, 4: 4}
	for _, raw := range asList(view["final_places"]) {
		p := asMap(raw)
		n := int(num(p["team_number"]))
		if int(num(p["place"])) != want[n] {
			t.Errorf("tied place team %d = %v, want %d", n, p["place"], want[n])
		}
	}
}

func TestRegattaCoreEventsAndSettingsImmutability(t *testing.T) {
	h := newRegattaHarness(t, 2)
	h.mustCreate(map[string]any{})
	// Creating/deleting tasks via core is rejected to keep exactly 3 tasks per round.
	for _, evType := range []string{"task.created", "task.deleted"} {
		_, err := h.call("on_core_event", []any{map[string]any{"type": evType, "data": map[string]any{}}}, luaengine.CallOptions{})
		expectBizError(t, err, "3 задачи")
	}
	// Teams count change event is allowed and does not corrupt state.
	if _, err := h.call("on_core_event", []any{map[string]any{"type": "teams.count_changed", "data": map[string]any{"count": 3}}}, luaengine.CallOptions{}); err != nil {
		t.Fatalf("teams event: %v", err)
	}
	// Settings: round count and max scores immutable; duration can change before start.
	propose := func(mutate func(map[string]any)) error {
		var s map[string]any
		_ = json.Unmarshal(h.settings, &s)
		mutate(s)
		res, err := h.call("on_settings_change", []any{s}, luaengine.CallOptions{AllowSettingsSet: true})
		if err != nil {
			return err
		}
		h.apply(res)
		return nil
	}
	if err := propose(func(s map[string]any) {
		s["round_count"] = 3
	}); err == nil {
		t.Fatal("changing round count must fail")
	}
	if err := propose(func(s map[string]any) {
		rounds := asList(s["rounds"])
		asMap(asMap(rounds[0])["max_scores"])["a"] = 99
	}); err == nil {
		t.Fatal("changing max_score must fail")
	}
	if err := propose(func(s map[string]any) {
		rounds := asList(s["rounds"])
		asMap(rounds[0])["duration_seconds"] = 45
	}); err != nil {
		t.Fatalf("changing duration before start: %v", err)
	}
	if _, err := h.action("round.start", nil); err != nil {
		t.Fatal(err)
	}
	if err := propose(func(s map[string]any) {
		rounds := asList(s["rounds"])
		asMap(rounds[0])["duration_seconds"] = 45
	}); err == nil {
		t.Fatal("changing duration after start must fail")
	}
	// Presenter view exposes action enable flags and current round data.
	pv := h.view("get_presenter_view")
	actions := asList(pv["actions"])
	enabled := map[string]bool{}
	for _, raw := range actions {
		a := asMap(raw)
		enabled[str(a["type"])] = a["enabled"] == true
	}
	if !enabled["round.pause"] || !enabled["round.finish"] || !enabled["round.extend"] || enabled["round.start"] || enabled["round.publish_results"] {
		t.Fatalf("presenter action flags in running = %#v", enabled)
	}
}

func TestRegattaMultipleRoundsAndEmptyTeams(t *testing.T) {
	// No teams: no attempts, table must still build without errors.
	h := newRegattaHarness(t, 0)
	h.mustCreate(map[string]any{
		"round_count": 1,
		"rounds":      []any{map[string]any{"duration_seconds": 60}},
	})
	h.mustAction("round.start", nil)
	h.mustAction("round.finish", nil)
	h.mustAction("round.publish_results", nil)
	view := h.view("get_class_view")
	if len(asList(view["teams"])) != 0 {
		t.Fatalf("expected no teams, got %#v", view["teams"])
	}
	pub := findPublishedRound(view, 1)
	if num(asList(pub["tasks"])[0].(map[string]any)["solved"]) != 0 {
		t.Fatal("empty teams must produce zero solved count")
	}
	if len(asList(view["final_places"])) != 0 {
		t.Fatal("empty teams must produce no places")
	}
}
