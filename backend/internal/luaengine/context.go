package luaengine

import (
	"encoding/json"
	"math"
	"strings"
	"time"

	lua "github.com/yuin/gopher-lua"
)

type callState struct {
	L                *lua.LState
	limits           Limits
	in               Input
	state            any
	origState        any
	stateSet         bool
	settings         any
	origSettings     any
	settingsSet      bool
	allowSettingsSet bool
	allowTaskCreate  bool
	finished         bool
	events           []EmittedEvent
	timers           []TimerOp
	taskCreates      []TaskCreate
	timerOps         int
	failMsg          string
	logs             []LogEntry
}

// buildContext constructs the per-callback ctx table exposed to Lua.
func (e *Engine) buildContext(cs *callState) *lua.LTable {
	L := cs.L
	ctx := L.NewTable()

	stateTbl := L.NewTable()
	stateTbl.RawSetString("get", L.NewFunction(func(L *lua.LState) int {
		L.Push(jsonToLua(L, cs.state))
		return 1
	}))
	stateTbl.RawSetString("set", L.NewFunction(func(L *lua.LState) int {
		v := L.CheckAny(1)
		val, err := luaToJSON(v)
		if err != nil {
			L.RaiseError("ctx.state.set: %s", err.Error())
			return 0
		}
		b, err := json.Marshal(val)
		if err != nil {
			L.RaiseError("ctx.state.set: %s", err.Error())
			return 0
		}
		if len(b) > cs.limits.MaxStateBytes {
			L.RaiseError("ctx.state.set: state size %d exceeds limit %d bytes", len(b), cs.limits.MaxStateBytes)
			return 0
		}
		cs.state = val
		cs.stateSet = true
		return 0
	}))
	ctx.RawSetString("state", stateTbl)

	settingsTbl := L.NewTable()
	settingsTbl.RawSetString("get", L.NewFunction(func(L *lua.LState) int {
		L.Push(jsonToLua(L, cs.settings))
		return 1
	}))
	settingsTbl.RawSetString("set", L.NewFunction(func(L *lua.LState) int {
		if !cs.allowSettingsSet {
			L.RaiseError("ctx.settings.set is only allowed in on_create and on_settings_change")
			return 0
		}
		v := L.CheckAny(1)
		val, err := luaToJSON(v)
		if err != nil {
			L.RaiseError("ctx.settings.set: %s", err.Error())
			return 0
		}
		b, err := json.Marshal(val)
		if err != nil {
			L.RaiseError("ctx.settings.set: %s", err.Error())
			return 0
		}
		if len(b) > cs.limits.MaxStateBytes {
			L.RaiseError("ctx.settings.set: settings size %d exceeds limit %d bytes", len(b), cs.limits.MaxStateBytes)
			return 0
		}
		if _, ok := val.(map[string]any); !ok {
			L.RaiseError("ctx.settings.set: settings must be a JSON object")
			return 0
		}
		cs.settings = val
		cs.settingsSet = true
		return 0
	}))
	ctx.RawSetString("settings", settingsTbl)

	ctx.RawSetString("emit", L.NewFunction(func(L *lua.LState) int {
		eventType := strings.TrimSpace(L.CheckString(1))
		if eventType == "" || len(eventType) > 128 {
			L.RaiseError("ctx.emit: event type must be a non-empty string up to 128 chars")
			return 0
		}
		if len(cs.events) >= cs.limits.MaxEvents {
			L.RaiseError("ctx.emit: too many events per callback (limit %d)", cs.limits.MaxEvents)
			return 0
		}
		data := []byte("{}")
		if L.GetTop() >= 2 {
			arg := L.Get(2)
			if arg != lua.LNil {
				val, err := luaToJSON(arg)
				if err != nil {
					L.RaiseError("ctx.emit: data: %s", err.Error())
					return 0
				}
				b, err := json.Marshal(val)
				if err != nil {
					L.RaiseError("ctx.emit: data: %s", err.Error())
					return 0
				}
				data = b
			}
		}
		if len(data) > cs.limits.MaxEventBytes {
			L.RaiseError("ctx.emit: event data size %d exceeds limit %d bytes", len(data), cs.limits.MaxEventBytes)
			return 0
		}
		audience := "internal"
		if L.GetTop() >= 3 && L.Get(3) != lua.LNil {
			audience = L.CheckString(3)
		}
		switch audience {
		case "public", "presenters", "internal":
		default:
			L.RaiseError("ctx.emit: invalid audience %q (expected public, presenters or internal)", audience)
			return 0
		}
		cs.events = append(cs.events, EmittedEvent{Type: eventType, Audience: audience, Data: data})
		return 0
	}))

	timerTbl := L.NewTable()
	timerTbl.RawSetString("after", L.NewFunction(func(L *lua.LState) int {
		delaySec := float64(L.CheckNumber(1))
		if delaySec < 0 || delaySec > cs.limits.MaxTimerDelay.Seconds() {
			L.RaiseError("ctx.timer.after: delay out of range (0..%g seconds)", cs.limits.MaxTimerDelay.Seconds())
			return 0
		}
		timerID := L.CheckString(2)
		if strings.TrimSpace(timerID) == "" || len(timerID) > 128 {
			L.RaiseError("ctx.timer.after: timer_id must be a non-empty string up to 128 chars")
			return 0
		}
		if cs.timerOps >= cs.limits.MaxTimers {
			L.RaiseError("ctx.timer.after: too many timer operations per callback (limit %d)", cs.limits.MaxTimers)
			return 0
		}
		data := []byte("{}")
		if L.GetTop() >= 3 {
			arg := L.Get(3)
			if arg != lua.LNil {
				val, err := luaToJSON(arg)
				if err != nil {
					L.RaiseError("ctx.timer.after: data: %s", err.Error())
					return 0
				}
				b, err := json.Marshal(val)
				if err != nil {
					L.RaiseError("ctx.timer.after: data: %s", err.Error())
					return 0
				}
				data = b
			}
		}
		if len(data) > cs.limits.MaxEventBytes {
			L.RaiseError("ctx.timer.after: data size %d exceeds limit %d bytes", len(data), cs.limits.MaxEventBytes)
			return 0
		}
		cs.timerOps++
		cs.timers = append(cs.timers, TimerOp{
			Op:      TimerOpAfter,
			TimerID: timerID,
			Delay:   durationFromSeconds(delaySec),
			Data:    data,
		})
		return 0
	}))
	timerTbl.RawSetString("cancel", L.NewFunction(func(L *lua.LState) int {
		timerID := L.CheckString(1)
		if strings.TrimSpace(timerID) == "" || len(timerID) > 128 {
			L.RaiseError("ctx.timer.cancel: timer_id must be a non-empty string up to 128 chars")
			return 0
		}
		if cs.timerOps >= cs.limits.MaxTimers {
			L.RaiseError("ctx.timer.cancel: too many timer operations per callback (limit %d)", cs.limits.MaxTimers)
			return 0
		}
		cs.timerOps++
		cs.timers = append(cs.timers, TimerOp{Op: TimerOpCancel, TimerID: timerID})
		return 0
	}))
	ctx.RawSetString("timer", timerTbl)

	ctx.RawSetString("log", L.NewFunction(func(L *lua.LState) int {
		level := strings.ToLower(strings.TrimSpace(L.CheckString(1)))
		switch level {
		case "debug", "info", "warn", "error":
		default:
			level = "info"
		}
		msg := L.CheckString(2)
		if len(msg) > 2000 {
			msg = msg[:2000]
		}
		cs.logs = append(cs.logs, LogEntry{Level: level, Message: msg})
		return 0
	}))

	ctx.RawSetString("fail", L.NewFunction(func(L *lua.LState) int {
		msg := strings.TrimSpace(L.CheckString(1))
		if msg == "" {
			msg = "Действие отклонено игровой логикой"
		}
		if len(msg) > 1000 {
			msg = msg[:1000]
		}
		cs.failMsg = msg
		L.RaiseError("__ctx_fail__")
		return 0
	}))

	gameTbl := L.NewTable()
	gameTbl.RawSetString("finish", L.NewFunction(func(L *lua.LState) int {
		cs.finished = true
		return 0
	}))
	gameTbl.RawSetString("is_finished", L.NewFunction(func(L *lua.LState) int {
		L.Push(lua.LBool(cs.finished))
		return 1
	}))
	ctx.RawSetString("game", gameTbl)

	timeTbl := L.NewTable()
	timeTbl.RawSetString("now", L.NewFunction(func(L *lua.LState) int {
		L.Push(lua.LNumber(cs.in.Now.UnixMilli()))
		return 1
	}))
	ctx.RawSetString("time", timeTbl)

	ctx.RawSetString("teams", L.NewTable())
	ctx.RawGetString("teams").(*lua.LTable).RawSetString("list", L.NewFunction(func(L *lua.LState) int {
		t := L.NewTable()
		for i, tm := range cs.in.Teams {
			row := L.NewTable()
			row.RawSetString("id", lua.LString(tm.ID))
			row.RawSetString("number", lua.LNumber(tm.Number))
			row.RawSetString("active", lua.LBool(tm.Active))
			t.RawSetInt(i+1, row)
		}
		L.Push(t)
		return 1
	}))

	ctx.RawSetString("tasks", L.NewTable())
	ctx.RawGetString("tasks").(*lua.LTable).RawSetString("list", L.NewFunction(func(L *lua.LState) int {
		t := L.NewTable()
		for i, tk := range cs.in.Tasks {
			row := L.NewTable()
			row.RawSetString("id", lua.LString(tk.ID))
			row.RawSetString("title", lua.LString(tk.Title))
			row.RawSetString("group_id", lua.LString(tk.GroupID))
			row.RawSetString("position", lua.LNumber(tk.Position))
			row.RawSetString("max_score", lua.LNumber(tk.MaxScore))
			t.RawSetInt(i+1, row)
		}
		L.Push(t)
		return 1
	}))
	ctx.RawGetString("tasks").(*lua.LTable).RawSetString("create", L.NewFunction(func(L *lua.LState) int {
		if !cs.allowTaskCreate {
			L.RaiseError("ctx.tasks.create is only allowed in on_create")
			return 0
		}
		if len(cs.taskCreates) >= 500 {
			L.RaiseError("ctx.tasks.create: too many tasks per callback (limit 500)")
			return 0
		}
		spec := L.CheckTable(1)
		titleVal := spec.RawGetString("title")
		if titleVal == lua.LNil {
			L.RaiseError("ctx.tasks.create: title is required")
			return 0
		}
		title := strings.TrimSpace(lua.LVAsString(titleVal))
		if title == "" || len([]rune(title)) > 300 {
			L.RaiseError("ctx.tasks.create: title must be 1..300 characters")
			return 0
		}
		groupID := ""
		if gv := spec.RawGetString("group_id"); gv != lua.LNil {
			groupID = strings.TrimSpace(lua.LVAsString(gv))
		}
		if groupID == "" {
			for _, g := range cs.in.Groups {
				if g.IsDefault {
					groupID = g.ID
					break
				}
			}
			if groupID == "" && len(cs.in.Groups) > 0 {
				groupID = cs.in.Groups[0].ID
			}
		}
		knownGroup := false
		for _, g := range cs.in.Groups {
			if g.ID == groupID {
				knownGroup = true
				break
			}
		}
		if !knownGroup {
			L.RaiseError("ctx.tasks.create: unknown group_id %q", groupID)
			return 0
		}
		maxScore := 0
		if mv := spec.RawGetString("max_score"); mv != lua.LNil {
			num, ok := mv.(lua.LNumber)
			if !ok || float64(num) != math.Trunc(float64(num)) || num < 0 || num > 1000000 {
				L.RaiseError("ctx.tasks.create: max_score must be an integer in 0..1000000")
				return 0
			}
			maxScore = int(num)
		}
		position := -1
		if pv := spec.RawGetString("position"); pv != lua.LNil {
			num, ok := pv.(lua.LNumber)
			if !ok || float64(num) != math.Trunc(float64(num)) || num < 0 || num > 1000000 {
				L.RaiseError("ctx.tasks.create: position must be a non-negative integer")
				return 0
			}
			position = int(num)
		}
		if position < 0 {
			maxPos := -1
			for _, tk := range cs.in.Tasks {
				if tk.Position > maxPos {
					maxPos = tk.Position
				}
			}
			for _, tc := range cs.taskCreates {
				if tc.Position > maxPos {
					maxPos = tc.Position
				}
			}
			position = maxPos + 1
		}
		cs.taskCreates = append(cs.taskCreates, TaskCreate{Title: title, GroupID: groupID, Position: position, MaxScore: maxScore})
		return 0
	}))

	ctx.RawSetString("attempts", L.NewTable())
	ctx.RawGetString("attempts").(*lua.LTable).RawSetString("list", L.NewFunction(func(L *lua.LState) int {
		t := L.NewTable()
		for i, a := range cs.in.Attempts {
			row := L.NewTable()
			row.RawSetString("seq", lua.LNumber(a.Seq))
			row.RawSetString("id", lua.LString(a.ID))
			row.RawSetString("team_id", lua.LString(a.TeamID))
			row.RawSetString("task_id", lua.LString(a.TaskID))
			row.RawSetString("score", lua.LNumber(a.Score))
			row.RawSetString("outcome", lua.LString(a.Outcome))
			row.RawSetString("created_at_ms", lua.LNumber(a.CreatedAtMs))
			t.RawSetInt(i+1, row)
		}
		L.Push(t)
		return 1
	}))

	ctx.RawSetString("task_groups", L.NewTable())
	ctx.RawGetString("task_groups").(*lua.LTable).RawSetString("list", L.NewFunction(func(L *lua.LState) int {
		t := L.NewTable()
		for i, g := range cs.in.Groups {
			row := L.NewTable()
			row.RawSetString("id", lua.LString(g.ID))
			row.RawSetString("name", lua.LString(g.Name))
			row.RawSetString("is_default", lua.LBool(g.IsDefault))
			t.RawSetInt(i+1, row)
		}
		L.Push(t)
		return 1
	}))

	return ctx
}

func durationFromSeconds(sec float64) time.Duration {
	return time.Duration(sec * float64(time.Second))
}
