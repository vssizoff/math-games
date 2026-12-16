package runtime

import (
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"

	"mathgames/backend/internal/luaengine"
)

type timerEntry struct {
	timer    *time.Timer
	instance uint64
	data     []byte
	fired    bool
}

// Scheduler keeps in-memory timers only. The durable source of truth is the
// game state: Lua re-creates timers from state in on_restore after a restart.
type Scheduler struct {
	mu         sync.Mutex
	timers     map[uuid.UUID]map[string]*timerEntry
	nextInst   uint64
	maxPerGame int
	fire       func(gameID uuid.UUID, timerID string, instance uint64, data []byte)
	logger     *slog.Logger
	stopped    bool
}

func NewScheduler(maxPerGame int, logger *slog.Logger, fire func(uuid.UUID, string, uint64, []byte)) *Scheduler {
	return &Scheduler{
		timers:     map[uuid.UUID]map[string]*timerEntry{},
		maxPerGame: maxPerGame,
		fire:       fire,
		logger:     logger,
	}
}

// ValidateApply simulates staged timer operations against the current schedule
// and reports an error if they would exceed the per-game timer limit.
// Must be called before commit (on the actor goroutine).
func (s *Scheduler) ValidateApply(gameID uuid.UUID, ops []luaengine.TimerOp) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing := map[string]bool{}
	for id, e := range s.timers[gameID] {
		if !e.fired {
			existing[id] = true
		}
	}
	for _, op := range ops {
		if op.Op == luaengine.TimerOpAfter {
			existing[op.TimerID] = true
		} else {
			delete(existing, op.TimerID)
		}
	}
	count := 0
	for _, active := range existing {
		if active {
			count++
		}
	}
	if count > s.maxPerGame {
		return &tooManyTimersError{limit: s.maxPerGame}
	}
	return nil
}

type tooManyTimersError struct{ limit int }

func (e *tooManyTimersError) Error() string {
	return "too many active timers (limit reached)"
}

// Apply applies committed timer operations. The caller must have validated them.
func (s *Scheduler) Apply(gameID uuid.UUID, ops []luaengine.TimerOp) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return
	}
	for _, op := range ops {
		s.cancelLocked(gameID, op.TimerID)
		if op.Op != luaengine.TimerOpAfter {
			continue
		}
		s.nextInst++
		inst := s.nextInst
		m := s.timers[gameID]
		if m == nil {
			m = map[string]*timerEntry{}
			s.timers[gameID] = m
		}
		entry := &timerEntry{instance: inst, data: op.Data}
		m[op.TimerID] = entry
		delay := op.Delay
		if delay < 0 {
			delay = 0
		}
		entry.timer = time.AfterFunc(delay, func() {
			s.onTimerFired(gameID, op.TimerID, inst)
		})
	}
}

func (s *Scheduler) cancelLocked(gameID uuid.UUID, timerID string) {
	m := s.timers[gameID]
	if m == nil {
		return
	}
	if e, ok := m[timerID]; ok {
		if e.timer != nil {
			e.timer.Stop()
		}
		delete(m, timerID)
	}
}

func (s *Scheduler) onTimerFired(gameID uuid.UUID, timerID string, instance uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return
	}
	m := s.timers[gameID]
	if m == nil {
		return
	}
	e, ok := m[timerID]
	if !ok || e.instance != instance {
		return
	}
	e.timer = nil
	e.fired = true
	data := e.data
	go s.fire(gameID, timerID, instance, data)
}

// IsCurrent reports whether the given timer instance is still pending and was
// not cancelled or replaced after firing.
func (s *Scheduler) IsCurrent(gameID uuid.UUID, timerID string, instance uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.timers[gameID]
	if m == nil {
		return false
	}
	e, ok := m[timerID]
	return ok && e.instance == instance && e.fired
}

// CompleteFired removes a fired timer entry after its callback has been processed.
func (s *Scheduler) CompleteFired(gameID uuid.UUID, timerID string, instance uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.timers[gameID]
	if m == nil {
		return
	}
	if e, ok := m[timerID]; ok && e.instance == instance {
		delete(m, timerID)
	}
}

// RemoveGame drops all timers of a game (used when no runtime exists).
func (s *Scheduler) RemoveGame(gameID uuid.UUID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, e := range s.timers[gameID] {
		if e.timer != nil {
			e.timer.Stop()
		}
		delete(s.timers[gameID], id)
	}
	delete(s.timers, gameID)
}

// StopAll cancels every timer and prevents future scheduling.
func (s *Scheduler) StopAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopped = true
	for gid, m := range s.timers {
		for id, e := range m {
			if e.timer != nil {
				e.timer.Stop()
			}
			delete(m, id)
		}
		delete(s.timers, gid)
	}
}
