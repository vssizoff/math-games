package luaengine

import (
	"fmt"
	"time"
)

// BusinessError is a controlled rejection raised by the game logic via ctx.fail.
// Its message is safe to show to the end user.
type BusinessError struct {
	Message string
}

func (e *BusinessError) Error() string { return e.Message }

// TechnicalError is a Lua runtime failure (syntax error, runtime error, timeout,
// serialization failure). Details are for server logs, not for end users.
type TechnicalError struct {
	Callback string
	Message  string
	Timeout  bool
}

func (e *TechnicalError) Error() string {
	return fmt.Sprintf("lua callback %s failed: %s", e.Callback, e.Message)
}

// Timer operation kinds.
const (
	TimerOpAfter  = "after"
	TimerOpCancel = "cancel"
)

// TimerOp describes a deferred timer operation staged by Lua.
type TimerOp struct {
	Op      string
	TimerID string
	Delay   time.Duration
	Data    []byte
}

// EmittedEvent is an event staged by Lua for commit.
type EmittedEvent struct {
	Type     string
	Audience string
	Data     []byte
}

// LogEntry is a log line produced by ctx.log.
type LogEntry struct {
	Level   string
	Message string
}
