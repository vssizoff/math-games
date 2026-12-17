package luaengine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	lua "github.com/yuin/gopher-lua"
)

// Limits configures Lua execution restrictions.
type Limits struct {
	Timeout        time.Duration
	MaxStateBytes  int
	MaxEventBytes  int
	MaxEvents      int
	MaxTimers      int
	MaxTimerDelay  time.Duration
	MaxActionBytes int
}

type Team struct {
	ID     string `json:"id"`
	Number int    `json:"number"`
	Active bool   `json:"active"`
}

type Task struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	GroupID  string `json:"group_id"`
	Position int    `json:"position"`
	MaxScore int    `json:"max_score"`
}

// Attempt is a read-only view of a non-cancelled core attempt available to Lua.
type Attempt struct {
	Seq         int64   `json:"seq"`
	ID          string  `json:"id"`
	TeamID      string  `json:"team_id"`
	TaskID      string  `json:"task_id"`
	Score       float64 `json:"score"`
	Outcome     string  `json:"outcome"`
	CreatedAtMs int64   `json:"created_at_ms"`
}

// TaskCreate is a task provisioning request staged by Lua (allowed in on_create).
type TaskCreate struct {
	Title    string `json:"title"`
	GroupID  string `json:"group_id"`
	Position int    `json:"position"`
	MaxScore int    `json:"max_score"`
}

type Group struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	IsDefault bool   `json:"is_default"`
}

// Input is the read-only snapshot passed into one Lua callback invocation.
type Input struct {
	BaseRevision int64
	State        []byte
	Settings     []byte
	Finished     bool
	Teams        []Team
	Tasks        []Task
	Groups       []Group
	Attempts     []Attempt
	Now          time.Time
}

// CallOptions controls callback invocation semantics.
type CallOptions struct {
	// View discards all staged effects and returns the callback value as Result.Value.
	View bool
	// Optional returns an empty result instead of an error when the callback is absent.
	Optional bool
	// AllowSettingsSet permits ctx.settings.set in this callback.
	AllowSettingsSet bool
	// AllowTaskCreate permits ctx.tasks.create (used by on_create to provision tasks via core).
	AllowTaskCreate bool
}

// Result contains the staged effects of a successful callback.
type Result struct {
	BaseRevision    int64
	State           []byte
	StateChanged    bool
	StateSet        bool
	Settings        []byte
	SettingsChanged bool
	SettingsSet     bool
	Finished        bool
	FinishedChanged bool
	Events          []EmittedEvent
	Timers          []TimerOp
	TaskCreates     []TaskCreate
	Logs            []LogEntry
	Value           any
}

// Engine owns one GopherLua LState for one game session. It is not safe for
// concurrent use; callers must serialize access (one actor goroutine per game).
type Engine struct {
	L           *lua.LState
	globals     *lua.LTable
	entry       *lua.LTable
	limits      Limits
	modules     map[string]string
	loaded      *lua.LTable // cache for require()
	callbackSet map[string]bool
}

var allowedCallbacks = []string{
	"on_create", "on_restore", "on_action", "on_attempt", "on_attempt_cancelled",
	"on_timer", "on_core_event", "get_class_view", "get_presenter_view", "on_settings_change",
}

// NewEngine creates an isolated Lua state, opens the restricted standard
// libraries, installs the package module loader and evaluates the entrypoint.
func NewEngine(entry string, modules map[string]string, limits Limits) (*Engine, error) {
	if limits.MaxStateBytes <= 0 {
		limits.MaxStateBytes = 1024 * 1024
	}
	if limits.MaxEventBytes <= 0 {
		limits.MaxEventBytes = 64 * 1024
	}
	if limits.MaxEvents <= 0 {
		limits.MaxEvents = 100
	}
	if limits.MaxTimers <= 0 {
		limits.MaxTimers = 100
	}
	if limits.Timeout <= 0 {
		limits.Timeout = 2 * time.Second
	}
	if limits.MaxTimerDelay <= 0 {
		limits.MaxTimerDelay = 30 * 24 * time.Hour
	}

	L := lua.NewState(lua.Options{SkipOpenLibs: true, RegistrySize: 2048, CallStackSize: 256})
	openLib := func(name string, fn lua.LGFunction) {
		L.Push(L.NewFunction(fn))
		L.Push(lua.LString(name))
		L.Call(1, 0)
	}
	openLib("", lua.OpenBase)
	openLib(lua.TabLibName, lua.OpenTable)
	openLib(lua.StringLibName, lua.OpenString)
	openLib(lua.MathLibName, lua.OpenMath)

	// Remove capabilities that are not needed and could touch the outside world.
	for _, name := range []string{
		"dofile", "loadfile", "loadstring", "load", "module", "collectgarbage",
		"newproxy", "gcinfo", "getfenv", "setfenv", "print", "require",
	} {
		L.SetGlobal(name, lua.LNil)
	}
	if strTbl, ok := L.GetGlobal(lua.StringLibName).(*lua.LTable); ok {
		strTbl.RawSetString("dump", lua.LNil)
	}

	e := &Engine{
		L:           L,
		globals:     L.Get(lua.GlobalsIndex).(*lua.LTable),
		limits:      limits,
		modules:     modules,
		loaded:      L.NewTable(),
		callbackSet: map[string]bool{},
	}

	requireFn := L.NewFunction(e.luaRequire)
	L.SetGlobal("require", requireFn)

	loadCtx, cancel := context.WithTimeout(context.Background(), limits.Timeout*5)
	defer cancel()
	L.SetContext(loadCtx)

	fn, err := L.LoadString(entry)
	if err != nil {
		L.Close()
		return nil, fmt.Errorf("load lua entrypoint: %w", err)
	}
	L.SetFEnv(fn, e.globals)
	if err := L.CallByParam(lua.P{Fn: fn, NRet: 1, Protect: true}); err != nil {
		L.Close()
		return nil, fmt.Errorf("evaluate lua entrypoint: %w", err)
	}
	ret := L.Get(-1)
	L.Pop(1)
	entryTbl, ok := ret.(*lua.LTable)
	if !ok {
		L.Close()
		return nil, fmt.Errorf("lua entrypoint must return a table, got %s", ret.Type().String())
	}
	for _, name := range allowedCallbacks {
		v := entryTbl.RawGetString(name)
		if v == lua.LNil {
			continue
		}
		if _, ok := v.(*lua.LFunction); !ok {
			L.Close()
			return nil, fmt.Errorf("lua callback %s must be a function, got %s", name, v.Type().String())
		}
		e.callbackSet[name] = true
	}
	e.entry = entryTbl
	L.SetContext(context.Background())
	return e, nil
}

// Close releases the underlying Lua state.
func (e *Engine) Close() {
	if e != nil && e.L != nil {
		e.L.Close()
		e.L = nil
	}
}

func (e *Engine) HasCallback(name string) bool { return e.callbackSet[name] }

// moduleEnv creates a fresh environment table for a module whose __index is the
// shared globals table, so modules can read globals but not pollute them.
func (e *Engine) moduleEnv() *lua.LTable {
	env := e.L.NewTable()
	mt := e.L.NewTable()
	mt.RawSetString("__index", e.globals)
	e.L.SetMetatable(env, mt)
	return env
}

func (e *Engine) luaRequire(L *lua.LState) int {
	name := L.CheckString(1)
	normalized := strings.ReplaceAll(name, ".", "/")
	if strings.Contains(normalized, "..") || strings.HasPrefix(normalized, "/") || strings.Contains(normalized, "\\") {
		L.RaiseError("require(%q): invalid module name", name)
		return 0
	}
	if cached := e.loaded.RawGetString(normalized); cached != lua.LNil {
		L.Push(cached)
		return 1
	}
	src, ok := e.modules[normalized]
	if !ok {
		if alt, ok2 := e.modules["modules/"+normalized]; ok2 {
			src = alt
			normalized = "modules/" + normalized
		}
	}
	if src == "" {
		L.RaiseError("require(%q): module not found in package", name)
		return 0
	}
	fn, err := L.LoadString(src)
	if err != nil {
		L.RaiseError("require(%q): %s", name, err.Error())
		return 0
	}
	L.SetFEnv(fn, e.moduleEnv())
	if err := L.CallByParam(lua.P{Fn: fn, NRet: 1, Protect: true}); err != nil {
		if _, isAPI := err.(*lua.ApiError); isAPI {
			L.RaiseError("require(%q): %s", name, err.Error())
			return 0
		}
		L.RaiseError("require(%q): %s", name, err.Error())
		return 0
	}
	val := L.Get(-1)
	L.Pop(1)
	if val == lua.LNil {
		val = lua.LTrue
	}
	e.loaded.RawSetString(normalized, val)
	L.Push(val)
	return 1
}

// Call invokes a Lua callback in this engine. It never panics; all failures are
// returned as *BusinessError or *TechnicalError.
func (e *Engine) Call(parent context.Context, callback string, in Input, args []any, opts CallOptions) (res *Result, err error) {
	base := &Result{
		BaseRevision: in.BaseRevision,
		State:        in.State,
		Settings:     in.Settings,
		Finished:     in.Finished,
	}
	if in.State == nil {
		base.State = []byte("{}")
	}
	if in.Settings == nil {
		base.Settings = []byte("{}")
	}
	if !e.callbackSet[callback] {
		if opts.Optional {
			if opts.View {
				base.Value = map[string]any{}
			}
			return base, nil
		}
		return nil, &TechnicalError{Callback: callback, Message: "callback is not defined"}
	}
	defer func() {
		if r := recover(); r != nil {
			res = nil
			err = &TechnicalError{Callback: callback, Message: fmt.Sprintf("panic: %v", r)}
		}
	}()

	var stateVal, settingsVal any
	dec := json.NewDecoder(strings.NewReader(string(in.State)))
	if err := dec.Decode(&stateVal); err != nil {
		return nil, &TechnicalError{Callback: callback, Message: "invalid stored state JSON: " + err.Error()}
	}
	dec = json.NewDecoder(strings.NewReader(string(in.Settings)))
	if err := dec.Decode(&settingsVal); err != nil {
		return nil, &TechnicalError{Callback: callback, Message: "invalid stored settings JSON: " + err.Error()}
	}
	if settingsVal == nil {
		settingsVal = map[string]any{}
	}

	cs := &callState{
		L:                e.L,
		limits:           e.limits,
		in:               in,
		state:            stateVal,
		origState:        stateVal,
		settings:         settingsVal,
		origSettings:     settingsVal,
		finished:         in.Finished,
		allowSettingsSet: opts.AllowSettingsSet,
		allowTaskCreate:  opts.AllowTaskCreate,
	}

	top := e.L.GetTop()
	defer func() { e.L.SetTop(top) }()

	L := e.L
	fn := e.entry.RawGetString(callback).(*lua.LFunction)
	ctxTbl := e.buildContext(cs)
	L.Push(fn)
	L.Push(ctxTbl)
	for _, a := range args {
		L.Push(jsonToLua(L, a))
	}

	callCtx, cancel := context.WithTimeout(parent, e.limits.Timeout)
	defer cancel()
	L.SetContext(callCtx)
	defer L.SetContext(context.Background())

	perr := L.PCall(1+len(args), 1, nil)
	var ret lua.LValue
	if perr == nil {
		ret = L.Get(-1)
		L.SetTop(top)
	} else {
		L.SetTop(top)
	}

	if cs.failMsg != "" {
		return nil, &BusinessError{Message: cs.failMsg}
	}
	if perr != nil {
		te := &TechnicalError{Callback: callback, Message: perr.Error()}
		if errors.Is(callCtx.Err(), context.DeadlineExceeded) || strings.Contains(perr.Error(), context.DeadlineExceeded.Error()) {
			te.Timeout = true
			te.Message = fmt.Sprintf("timeout after %s", e.limits.Timeout)
		}
		return nil, te
	}

	out := base
	out.Logs = cs.logs

	if opts.View {
		if ret == nil || ret == lua.LNil {
			out.Value = map[string]any{}
		} else {
			v, convErr := luaToJSON(ret)
			if convErr != nil {
				return nil, &TechnicalError{Callback: callback, Message: "invalid view return value: " + convErr.Error()}
			}
			out.Value = v
		}
		return out, nil
	}

	if ret != nil && ret != lua.LNil {
		if v, convErr := luaToJSON(ret); convErr == nil {
			out.Value = v
		}
	}
	if cs.stateSet && !reflect.DeepEqual(cs.state, cs.origState) {
		b, mErr := json.Marshal(cs.state)
		if mErr != nil {
			return nil, &TechnicalError{Callback: callback, Message: "marshal state: " + mErr.Error()}
		}
		out.State = b
		out.StateChanged = true
	}
	out.SettingsSet = cs.settingsSet
	if cs.settingsSet && !reflect.DeepEqual(cs.settings, cs.origSettings) {
		b, mErr := json.Marshal(cs.settings)
		if mErr != nil {
			return nil, &TechnicalError{Callback: callback, Message: "marshal settings: " + mErr.Error()}
		}
		out.Settings = b
		out.SettingsChanged = true
	}
	if cs.finished != in.Finished {
		out.Finished = cs.finished
		out.FinishedChanged = true
	}
	out.Events = cs.events
	out.Timers = cs.timers
	out.TaskCreates = cs.taskCreates
	return out, nil
}
