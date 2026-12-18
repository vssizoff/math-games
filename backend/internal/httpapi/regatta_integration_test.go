package httpapi_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func regattaLuaView(t *testing.T, ts *testStack, gameID string) map[string]any {
	t.Helper()
	cv := ts.classView(gameID)
	return cv["lua_view"].(map[string]any)
}

func regattaLen(value any) int {
	switch v := value.(type) {
	case []any:
		return len(v)
	case map[string]any:
		return len(v)
	default:
		return 0
	}
}

func TestIntegrationRegattaFlow(t *testing.T) {
	ts := newStack(t)
	admin, _ := ts.devLogin("admin", true)
	alice, _ := ts.devLogin("alice", false)
	anon := newHTTPClient(t)
	ts.activateType(admin, "regatta", "custom", true)

	settings := map[string]any{
		"round_count": 2,
		"rounds": []any{
			map[string]any{
				"duration_seconds": 120,
				"max_scores":       map[string]any{"a": 10, "g": 5, "l": 2},
			},
			map[string]any{
				"duration_seconds": 60,
				"max_scores":       map[string]any{"a": 4, "g": 3, "l": 1},
			},
		},
	}
	gameID, _ := ts.createGame(alice, "Регата HTTP", "regatta", 3, settings)
	classURL := "/api/games/" + gameID + "/class-view"

	// on_create provisions exactly three tasks per round with configured max scores.
	resp := ts.request(alice, "GET", "/api/games/"+gameID+"/tasks", nil)
	expectStatus(t, resp, 200, "list regatta tasks")
	taskList := resp.Body["tasks"].([]any)
	if len(taskList) != 6 {
		t.Fatalf("expected 6 provisioned tasks, got %d: %s", len(taskList), string(resp.Raw))
	}
	wantTitles := []string{"А1", "Г1", "Л1", "А2", "Г2", "Л2"}
	wantMax := []int{10, 5, 2, 4, 3, 1}
	taskIDs := map[string]string{}
	for i, item := range taskList {
		m := item.(map[string]any)
		if m["title"] != wantTitles[i] || int(m["position"].(float64)) != i || int(m["max_score"].(float64)) != wantMax[i] {
			t.Fatalf("unexpected task %d: %v", i, m)
		}
		taskIDs[m["title"].(string)] = m["id"].(string)
	}

	// Team IDs by number.
	resp = ts.request(alice, "GET", "/api/games/"+gameID+"/teams", nil)
	expectStatus(t, resp, 200, "list regatta teams")
	teamIDs := map[int]string{}
	for _, item := range resp.Body["teams"].([]any) {
		m := item.(map[string]any)
		teamIDs[int(m["number"].(float64))] = m["id"].(string)
	}

	// Initial state and presenter controls.
	view := regattaLuaView(t, ts, gameID)
	if view["phase"] != "waiting" || view["round"] != nil || regattaLen(view["published_rounds"]) != 0 {
		t.Fatalf("unexpected initial view: %v", view)
	}
	actionEnabled := func(v map[string]any) map[string]bool {
		out := map[string]bool{}
		for _, item := range v["actions"].([]any) {
			m := item.(map[string]any)
			out[m["type"].(string)] = m["enabled"].(bool)
		}
		return out
	}
	postAction := func(actionType, actionID string, payload map[string]any) *apiResp {
		t.Helper()
		if payload == nil {
			payload = map[string]any{}
		}
		return ts.request(alice, "POST", "/api/games/"+gameID+"/actions", map[string]any{
			"type": actionType, "payload": payload, "action_id": actionID,
		})
	}
	postAttempt := func(teamNumber int, title string, score float64, actionID string) *apiResp {
		t.Helper()
		return ts.request(alice, "POST", "/api/games/"+gameID+"/attempts", map[string]any{
			"team_id": teamIDs[teamNumber], "task_id": taskIDs[title], "score": score,
			"outcome": "scored", "action_id": actionID,
		})
	}

	resp = ts.request(alice, "GET", "/api/games/"+gameID+"/presenter-view", nil)
	expectStatus(t, resp, 200, "regatta presenter view")
	pv := resp.Body["lua_view"].(map[string]any)
	actions := actionEnabled(pv)
	if !actions["round.start"] || actions["round.next"] || actions["round.pause"] || actions["round.resume"] ||
		actions["round.extend"] || actions["round.finish"] || actions["round.publish_results"] {
		t.Fatalf("unexpected initial actions: %v", actions)
	}

	// Attempts before the round starts are rejected and not persisted.
	expectError(t, postAttempt(1, "А1", 5, "before-start"), 422, "rejected", "attempt before round")
	var count int
	if err := ts.pool.QueryRow(context.Background(), `SELECT count(*) FROM attempts WHERE game_id = $1`, gameID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("rejected attempt was persisted: count=%d", count)
	}

	// Adding an extra task through core is rejected by on_core_event.
	resp = ts.request(alice, "POST", "/api/games/"+gameID+"/tasks", map[string]any{"title": "Лишняя"})
	expectError(t, resp, 422, "rejected", "extra task rejected")

	// Start round 1.
	expectStatus(t, postAction("round.start", "start-1", map[string]any{"round": 1}), 200, "start round 1")
	view = regattaLuaView(t, ts, gameID)
	round1 := view["round"].(map[string]any)
	if view["phase"] != "playing" || round1["status"] != "running" || round1["deadline_ms"].(float64) <= view["now_ms"].(float64) {
		t.Fatalf("unexpected running view: %v", view)
	}
	expectError(t, postAction("round.start", "start-again", map[string]any{"round": 1}), 422, "rejected", "start twice")

	// Pause/resume, then extend.
	expectStatus(t, postAction("round.pause", "pause-1", nil), 200, "pause round 1")
	view = regattaLuaView(t, ts, gameID)
	round1 = view["round"].(map[string]any)
	if round1["status"] != "paused" || round1["remaining_ms"].(float64) <= 0 || round1["deadline_ms"].(float64) != 0 {
		t.Fatalf("unexpected paused view: %v", round1)
	}
	expectError(t, postAction("round.extend", "extend-paused", map[string]any{"minutes": 1}), 422, "rejected", "extend while paused")
	expectStatus(t, postAction("round.resume", "resume-1", nil), 200, "resume round 1")
	expectStatus(t, postAction("round.extend", "extend-1", map[string]any{"minutes": 2}), 200, "extend round 1")
	view = regattaLuaView(t, ts, gameID)
	round1 = view["round"].(map[string]any)
	if round1["status"] != "running" || round1["added_seconds"].(float64) != 120 {
		t.Fatalf("unexpected extended round: %v", round1)
	}

	// Settings cannot change after the game started.
	resp = ts.request(alice, "PUT", "/api/games/"+gameID+"/settings", map[string]any{
		"round_count": 2,
		"rounds": []any{
			map[string]any{"duration_seconds": 30, "max_scores": map[string]any{"a": 10, "g": 5, "l": 2}},
			map[string]any{"duration_seconds": 60, "max_scores": map[string]any{"a": 4, "g": 3, "l": 1}},
		},
	})
	expectError(t, resp, 422, "rejected", "settings immutable after start")

	// Attempts while running are rejected.
	expectError(t, postAttempt(1, "А1", 5, "during-running"), 422, "rejected", "attempt while running")

	// Finish early -> checking. Next round is forbidden until publish.
	expectStatus(t, postAction("round.finish", "finish-1", nil), 200, "finish round 1")
	view = regattaLuaView(t, ts, gameID)
	if view["round"].(map[string]any)["status"] != "checking" {
		t.Fatalf("expected checking after finish: %v", view)
	}
	expectError(t, postAction("round.next", "next-too-early", map[string]any{"round": 2}), 422, "rejected", "next before publish")

	// Standard core attempts during checking; last non-cancelled attempt wins.
	expectStatus(t, postAttempt(1, "А1", 7, "a1-7"), 201, "team1 A1 7")
	resp = postAttempt(1, "А1", 3, "a1-3")
	expectStatus(t, resp, 201, "team1 A1 3")
	cancelID := resp.Body["attempt"].(map[string]any)["id"].(string)
	expectStatus(t, ts.request(alice, "POST", "/api/games/"+gameID+"/attempts/"+cancelID+"/cancel", map[string]any{
		"reason": "ошибка", "action_id": "a1-cancel",
	}), 200, "cancel team1 A1 3")
	expectStatus(t, postAttempt(2, "А1", 10, "a1-team2-10"), 201, "team2 A1 10")
	expectStatus(t, postAttempt(1, "Г1", 4, "g1-team1-4"), 201, "team1 G1 4")
	expectStatus(t, postAttempt(3, "Г1", 5, "g1-team3-5"), 201, "team3 G1 5")
	expectStatus(t, postAttempt(3, "Л1", 2, "l1-team3-2"), 201, "team3 L1 2")
	expectError(t, postAttempt(3, "Г1", 6, "g1-over-max"), 422, "rejected", "score above task max")
	if err := ts.pool.QueryRow(context.Background(), `SELECT count(*) FROM attempts WHERE game_id = $1`, gameID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 6 {
		t.Fatalf("expected 6 stored attempts, got %d", count)
	}

	// Unpublished round results are not exposed in the public class view.
	view = regattaLuaView(t, ts, gameID)
	if regattaLen(view["published_rounds"]) != 0 {
		t.Fatalf("unpublished round leaked into public view: %v", view["published_rounds"])
	}
	// Public response must not expose checking-phase attempts or unpublished results.
	rawBeforePublish := string(ts.request(anon, "GET", classURL, nil).Raw)
	if strings.Contains(rawBeforePublish, "published_rounds\":[{") {
		t.Fatalf("unpublished round leaked in raw class response: %s", rawBeforePublish)
	}

	// Publish round 1.
	expectStatus(t, postAction("round.publish_results", "publish-1", map[string]any{"round": 1}), 200, "publish round 1")
	view = regattaLuaView(t, ts, gameID)
	published := view["published_rounds"].([]any)
	if len(published) != 1 {
		t.Fatalf("expected one published round: %v", published)
	}
	pubRound := published[0].(map[string]any)
	pubTasks := pubRound["tasks"].([]any)
	if len(pubTasks) != 3 {
		t.Fatalf("expected 3 published tasks: %v", pubTasks)
	}
	for i, label := range []string{"А1", "Г1", "Л1"} {
		if pubTasks[i].(map[string]any)["label"] != label {
			t.Fatalf("published task order mismatch: %v", pubTasks)
		}
	}
	// Team totals: team1=7+4=11, team2=10, team3=5+2=7, sorted desc.
	teams := view["teams"].([]any)
	wantTotals := []float64{11, 10, 7}
	for i, item := range teams {
		m := item.(map[string]any)
		if int(m["team_number"].(float64)) != i+1 || m["total"].(float64) != wantTotals[i] {
			t.Fatalf("unexpected sorted team row %d: %v", i, m)
		}
	}
	team1Scores := teams[0].(map[string]any)["scores"].(map[string]any)
	if team1Scores[taskIDs["А1"]].(float64) != 7 {
		t.Fatalf("cancelled attempt should restore previous score 7, got %v", team1Scores[taskIDs["А1"]])
	}
	// Stats counts on published tasks.
	wantSolved := []float64{2, 2, 1}
	wantFull := []float64{1, 1, 1}
	for i, item := range pubTasks {
		task := item.(map[string]any)
		if task["solved"].(float64) != wantSolved[i] || task["full_score"].(float64) != wantFull[i] {
			t.Fatalf("unexpected task stats %d: %v", i, task)
		}
	}

	// After publish, extend is forbidden, next round is allowed.
	resp = ts.request(alice, "GET", "/api/games/"+gameID+"/presenter-view", nil)
	expectStatus(t, resp, 200, "presenter view after publish")
	actions = actionEnabled(resp.Body["lua_view"].(map[string]any))
	if actions["round.extend"] || actions["round.publish_results"] || !actions["round.next"] {
		t.Fatalf("unexpected actions after publish: %v", actions)
	}
	expectError(t, postAction("round.extend", "extend-after-publish", map[string]any{"minutes": 1}), 422, "rejected", "extend after publish")

	// Score change after publish updates the public table; cancelling restores it.
	resp = postAttempt(1, "А1", 8, "a1-post-publish-8")
	expectStatus(t, resp, 201, "post-publish score")
	postPublishAttemptID := resp.Body["attempt"].(map[string]any)["id"].(string)
	view = regattaLuaView(t, ts, gameID)
	if got := view["teams"].([]any)[0].(map[string]any)["scores"].(map[string]any)[taskIDs["А1"]].(float64); got != 8 {
		t.Fatalf("post-publish score not reflected: %v", got)
	}
	expectStatus(t, ts.request(alice, "POST", "/api/games/"+gameID+"/attempts/"+postPublishAttemptID+"/cancel", map[string]any{
		"action_id": "cancel-post-publish",
	}), 200, "cancel post-publish score")
	view = regattaLuaView(t, ts, gameID)
	if got := view["teams"].([]any)[0].(map[string]any)["scores"].(map[string]any)[taskIDs["А1"]].(float64); got != 7 {
		t.Fatalf("post-publish cancellation should restore 7, got %v", got)
	}

	// Start round 2, finish, score a tie, publish -> results ready, game still active.
	expectStatus(t, postAction("round.next", "next-2", map[string]any{"round": 2}), 200, "start round 2")
	view = regattaLuaView(t, ts, gameID)
	if view["current_round"].(float64) != 2 || view["round"].(map[string]any)["status"] != "running" {
		t.Fatalf("unexpected round 2 view: %v", view)
	}
	expectStatus(t, postAction("round.finish", "finish-2", nil), 200, "finish round 2")
	expectStatus(t, postAttempt(2, "А2", 1, "a2-team2-1"), 201, "team2 A2 1")
	expectStatus(t, postAction("round.publish_results", "publish-2", map[string]any{"round": 2}), 200, "publish round 2")

	view = regattaLuaView(t, ts, gameID)
	cv := ts.classView(gameID)
	if cv["game"].(map[string]any)["finished"] != false || view["finished"] != false || view["phase"] != "playing" || view["all_published"] != true {
		t.Fatalf("last publish must not finish regatta: cv=%v view=%v", cv["game"], view)
	}
	published = view["published_rounds"].([]any)
	if len(published) != 2 || published[0].(map[string]any)["number"].(float64) != 2 || published[1].(map[string]any)["number"].(float64) != 1 {
		t.Fatalf("published rounds should be latest first: %v", published)
	}
	// team1=11, team2=11, team3=7 -> tied places 1,1,3.
	places := view["final_places"].([]any)
	if len(places) != 3 {
		t.Fatalf("expected 3 final places: %v", places)
	}
	wantPlaces := []float64{1, 1, 3}
	for i, item := range places {
		m := item.(map[string]any)
		if m["place"].(float64) != wantPlaces[i] || int(m["team_number"].(float64)) != i+1 {
			t.Fatalf("unexpected final place %d: %v", i, m)
		}
	}
	// Game remains editable after the last publish: score changes update places.
	resp = postAttempt(1, "А2", 2, "a2-team1-post-last")
	expectStatus(t, resp, 201, "post-last-publish score")
	postLastAttemptID := resp.Body["attempt"].(map[string]any)["id"].(string)
	view = regattaLuaView(t, ts, gameID)
	if got := view["teams"].([]any)[0].(map[string]any); got["team_number"].(float64) != 1 || got["total"].(float64) != 13 {
		t.Fatalf("post-last-publish score not reflected: %v", got)
	}
	places = view["final_places"].([]any)
	wantPlaces = []float64{1, 2, 3}
	for i, item := range places {
		m := item.(map[string]any)
		if m["place"].(float64) != wantPlaces[i] || int(m["team_number"].(float64)) != i+1 {
			t.Fatalf("unexpected updated final place %d: %v", i, m)
		}
	}
	expectStatus(t, ts.request(alice, "POST", "/api/games/"+gameID+"/attempts/"+postLastAttemptID+"/cancel", map[string]any{
		"action_id": "cancel-post-last",
	}), 200, "cancel post-last-publish score")
	view = regattaLuaView(t, ts, gameID)
	if got := view["teams"].([]any)[0].(map[string]any)["total"].(float64); got != 11 {
		t.Fatalf("post-last-publish cancellation should restore 11, got %v", got)
	}

	// Separate "Завершить игру" endpoint finishes the game and closes edits.
	expectStatus(t, ts.request(alice, "POST", "/api/games/"+gameID+"/finish", nil), 200, "finish regatta game")
	view = regattaLuaView(t, ts, gameID)
	cv = ts.classView(gameID)
	if cv["game"].(map[string]any)["finished"] != true || view["finished"] != true || view["phase"] != "finished" || view["all_published"] != true {
		t.Fatalf("expected finished regatta after explicit finish: cv=%v view=%v", cv["game"], view)
	}
	expectError(t, postAttempt(1, "А2", 1, "after-finish"), 409, "game_finished", "attempt after game finish")

	// plugin_state stays compact: no score/attempt/team copies.
	resp = ts.request(alice, "GET", "/api/games/"+gameID+"/state", nil)
	expectStatus(t, resp, 200, "get regatta state")
	state := resp.Body["state"].(map[string]any)
	if state["phase"] != "finished" || len(state["rounds"].([]any)) != 2 {
		t.Fatalf("unexpected persisted state: %v", state)
	}
	for _, forbidden := range []string{"scores", "attempts", "teams", "results", "final_places"} {
		if _, ok := state[forbidden]; ok {
			t.Fatalf("plugin_state must not contain %q: %v", forbidden, state)
		}
	}
	stateRaw, _ := json.Marshal(state)
	if len(stateRaw) > 4096 {
		t.Fatalf("plugin_state unexpectedly large: %d bytes", len(stateRaw))
	}
	// Unpublished/timer fixtures absent; round has control fields only.
	roundState := state["rounds"].([]any)[1].(map[string]any)
	if roundState["status"] != "published" || roundState["published"] != true || roundState["timer_revision"].(float64) < 1 {
		t.Fatalf("unexpected round state: %v", roundState)
	}
}

func TestIntegrationRegattaTimerRestore(t *testing.T) {
	ts := newStack(t)
	admin, _ := ts.devLogin("admin", true)
	alice, _ := ts.devLogin("alice", false)
	ts.activateType(admin, "regatta", "custom", true)

	gameID, _ := ts.createGame(alice, "Регата таймер", "regatta", 2, map[string]any{
		"round_count": 1,
		"rounds": []any{
			map[string]any{
				"duration_seconds": 600,
				"max_scores":       map[string]any{"a": 10, "g": 10, "l": 10},
			},
		},
	})
	resp := ts.request(alice, "POST", "/api/games/"+gameID+"/actions", map[string]any{
		"type": "round.start", "payload": map[string]any{"round": 1}, "action_id": "timer-start",
	})
	expectStatus(t, resp, 200, "start timer round")

	// Shorten the persisted deadline and simulate backend restart.
	resp = ts.request(alice, "GET", "/api/games/"+gameID+"/state", nil)
	expectStatus(t, resp, 200, "get timer state")
	state := resp.Body["state"].(map[string]any)
	roundState := state["rounds"].([]any)[0].(map[string]any)
	roundState["deadline_ms"] = float64(time.Now().Add(700 * time.Millisecond).UnixMilli())
	resp = ts.request(alice, "PUT", "/api/games/"+gameID+"/state", map[string]any{"state": state, "reason": "ускорить таймер"})
	expectStatus(t, resp, 200, "edit timer deadline")

	ts.svc.Runtime.Shutdown()
	ts.svc.InitRuntime()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ts.svc.Runtime.RestoreAll(ctx)

	deadline := time.Now().Add(5 * time.Second)
	for {
		view := regattaLuaView(t, ts, gameID)
		if view["round"].(map[string]any)["status"] == "checking" {
			if regattaLen(view["published_rounds"]) != 0 {
				t.Fatalf("timer expiry must not auto-publish: %v", view)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("restored regatta timer did not expire: %v", view)
		}
		time.Sleep(100 * time.Millisecond)
	}
	resp = ts.request(alice, "GET", "/api/games/"+gameID+"/history?event_type=round.time_expired", nil)
	expectStatus(t, resp, 200, "history time_expired")
	items := resp.Body["items"].([]any)
	if len(items) == 0 {
		t.Fatalf("expected round.time_expired event")
	}
	data := items[0].(map[string]any)["data"].(map[string]any)
	if data["reason"] != "timer" || data["round"].(float64) != 1 {
		t.Fatalf("unexpected time_expired event: %v", items[0])
	}

	// Extending an expired-but-unpublished round resumes it with new deadline.
	resp = ts.request(alice, "POST", "/api/games/"+gameID+"/actions", map[string]any{
		"type": "round.extend", "payload": map[string]any{"minutes": 1}, "action_id": "extend-expired",
	})
	expectStatus(t, resp, 200, "extend checking round")
	view := regattaLuaView(t, ts, gameID)
	round := view["round"].(map[string]any)
	if round["status"] != "running" || round["deadline_ms"].(float64) <= view["now_ms"].(float64) || round["added_seconds"].(float64) != 60 {
		t.Fatalf("unexpected extended checking round: %v", round)
	}
}
