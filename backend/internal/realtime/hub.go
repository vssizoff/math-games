package realtime

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Roles used for WebSocket subscriptions.
const (
	RoleClass     = "class"
	RolePresenter = "presenter"
)

// Client is one WebSocket connection (one tab).
type Client struct {
	ID          uuid.UUID
	GameID      uuid.UUID
	Role        string
	UserID      uuid.UUID
	Username    string
	DisplayName string
	TabID       string
	ConnectedAt time.Time

	send   chan []byte
	ctx    context.Context
	cancel context.CancelFunc
}

// Send returns the channel consumed by the connection's write pump.
func (c *Client) Send() <-chan []byte { return c.send }

// Done is closed when the client is kicked or the connection ends.
func (c *Client) Done() <-chan struct{} { return c.ctx.Done() }

// Close terminates the connection.
func (c *Client) Close() { c.cancel() }

// Ctx returns the client lifetime context, cancelled on close/kick.
func (c *Client) Ctx() context.Context { return c.ctx }

// TrySend enqueues a message without blocking. A slow client is disconnected.
func (c *Client) TrySend(msg []byte) {
	select {
	case c.send <- msg:
	case <-c.ctx.Done():
	default:
		c.cancel()
	}
}

type lockKey struct {
	TaskID uuid.UUID
	TeamID uuid.UUID
}

// Lock describes an active task/team lock.
type Lock struct {
	TaskID      uuid.UUID `json:"task_id"`
	TeamID      uuid.UUID `json:"team_id"`
	PresenterID uuid.UUID `json:"presenter_id"`
	Username    string    `json:"username"`
	TabID       string    `json:"tab_id"`
	DisplayName string    `json:"display_name"`

	clientID   uuid.UUID
	acquiredAt time.Time
}

// TabPresence describes one connected presenter tab.
type TabPresence struct {
	UserID      uuid.UUID `json:"user_id"`
	Username    string    `json:"username"`
	DisplayName string    `json:"display_name"`
	TabID       string    `json:"tab_id"`
	ConnectedAt time.Time `json:"connected_at"`
}

type room struct {
	class     map[*Client]struct{}
	presenter map[*Client]struct{}
	locks     map[lockKey]*Lock
}

// Hub tracks WebSocket subscriptions, presenter presence and task/team locks.
type Hub struct {
	mu     sync.RWMutex
	rooms  map[uuid.UUID]*room
	logger *slog.Logger
}

func NewHub(logger *slog.Logger) *Hub {
	return &Hub{rooms: map[uuid.UUID]*room{}, logger: logger}
}

func (h *Hub) roomLocked(gameID uuid.UUID) *room {
	r := h.rooms[gameID]
	if r == nil {
		r = &room{
			class:     map[*Client]struct{}{},
			presenter: map[*Client]struct{}{},
			locks:     map[lockKey]*Lock{},
		}
		h.rooms[gameID] = r
	}
	return r
}

// NewClient constructs a client bound to a cancellable context.
func NewClient(parent context.Context, gameID uuid.UUID, role string, userID uuid.UUID, username, displayName, tabID string) *Client {
	ctx, cancel := context.WithCancel(parent)
	return &Client{
		ID:          uuid.New(),
		GameID:      gameID,
		Role:        role,
		UserID:      userID,
		Username:    username,
		DisplayName: displayName,
		TabID:       tabID,
		ConnectedAt: time.Now().UTC(),
		send:        make(chan []byte, 128),
		ctx:         ctx,
		cancel:      cancel,
	}
}

// Register adds a client to its game room. If another presenter connection of
// the same user has the same tab_id, the old connection is closed first.
func (h *Hub) Register(c *Client) {
	var replaced []*Client
	h.mu.Lock()
	r := h.roomLocked(c.GameID)
	if c.Role == RolePresenter {
		for old := range r.presenter {
			if old.UserID == c.UserID && old.TabID == c.TabID {
				replaced = append(replaced, old)
			}
		}
		for _, old := range replaced {
			delete(r.presenter, old)
			h.releaseLocksLocked(r, old.ID)
		}
		r.presenter[c] = struct{}{}
	} else {
		r.class[c] = struct{}{}
	}
	h.mu.Unlock()
	for _, old := range replaced {
		old.Close()
	}
	if c.Role == RolePresenter {
		h.BroadcastSnapshots(c.GameID)
	}
}

// Unregister removes a client, releases all locks owned by this connection and
// broadcasts updated presence/locks to the remaining presenters.
func (h *Hub) Unregister(c *Client) {
	h.mu.Lock()
	r := h.rooms[c.GameID]
	if r != nil {
		if c.Role == RolePresenter {
			if _, ok := r.presenter[c]; ok {
				delete(r.presenter, c)
				h.releaseLocksLocked(r, c.ID)
			}
		} else {
			delete(r.class, c)
		}
		if len(r.class) == 0 && len(r.presenter) == 0 && len(r.locks) == 0 {
			delete(h.rooms, c.GameID)
		}
	}
	h.mu.Unlock()
	c.cancel()
	if c.Role == RolePresenter {
		h.BroadcastSnapshots(c.GameID)
	}
}

func (h *Hub) releaseLocksLocked(r *room, clientID uuid.UUID) {
	for k, l := range r.locks {
		if l.clientID == clientID {
			delete(r.locks, k)
		}
	}
}

// CloseGame closes every WebSocket connection subscribed to a game and drops
// its room. Used when a game is deleted.
func (h *Hub) CloseGame(gameID uuid.UUID) {
	var clients []*Client
	h.mu.Lock()
	if r := h.rooms[gameID]; r != nil {
		for c := range r.class {
			clients = append(clients, c)
		}
		for c := range r.presenter {
			clients = append(clients, c)
		}
		delete(h.rooms, gameID)
	}
	h.mu.Unlock()
	for _, c := range clients {
		c.Close()
	}
}

// KickPresenter closes all presenter connections of a user for a game.
func (h *Hub) KickPresenter(gameID, userID uuid.UUID) {
	var clients []*Client
	h.mu.RLock()
	if r := h.rooms[gameID]; r != nil {
		for c := range r.presenter {
			if c.UserID == userID {
				clients = append(clients, c)
			}
		}
	}
	h.mu.RUnlock()
	for _, c := range clients {
		c.Close()
	}
}

// PublishRaw sends an already-marshaled WebSocket message to all subscribers of
// the game allowed to see the given audience.
func (h *Hub) PublishRaw(gameID uuid.UUID, audience string, msg []byte) {
	h.mu.RLock()
	r := h.rooms[gameID]
	var classTargets, presenterTargets []*Client
	if r != nil {
		if audience == "public" {
			for c := range r.class {
				classTargets = append(classTargets, c)
			}
		}
		if audience == "public" || audience == "presenters" {
			for c := range r.presenter {
				presenterTargets = append(presenterTargets, c)
			}
		}
	}
	h.mu.RUnlock()
	for _, c := range classTargets {
		c.TrySend(msg)
	}
	for _, c := range presenterTargets {
		c.TrySend(msg)
	}
}

// AcquireLock tries to lock (task, team) for the client's tab.
// On conflict it returns the current holder.
func (h *Hub) AcquireLock(c *Client, taskID, teamID uuid.UUID) (bool, *Lock) {
	if c.Role != RolePresenter {
		return false, nil
	}
	key := lockKey{TaskID: taskID, TeamID: teamID}
	h.mu.Lock()
	r := h.roomLocked(c.GameID)
	if existing, ok := r.locks[key]; ok {
		if existing.clientID == c.ID {
			cp := *existing
			h.mu.Unlock()
			return true, &cp
		}
		cp := *existing
		h.mu.Unlock()
		return false, &cp
	}
	l := &Lock{
		TaskID:      taskID,
		TeamID:      teamID,
		PresenterID: c.UserID,
		Username:    c.Username,
		DisplayName: c.DisplayName,
		TabID:       c.TabID,
		clientID:    c.ID,
		acquiredAt:  time.Now().UTC(),
	}
	r.locks[key] = l
	h.mu.Unlock()
	h.BroadcastSnapshots(c.GameID)
	return true, nil
}

// ReleaseLock releases a lock only if it is owned by the given client.
func (h *Hub) ReleaseLock(c *Client, taskID, teamID uuid.UUID) {
	key := lockKey{TaskID: taskID, TeamID: teamID}
	changed := false
	h.mu.Lock()
	if r := h.rooms[c.GameID]; r != nil {
		if l, ok := r.locks[key]; ok && l.clientID == c.ID {
			delete(r.locks, key)
			changed = true
		}
	}
	h.mu.Unlock()
	if changed {
		h.BroadcastSnapshots(c.GameID)
	}
}

// PresenceTabs returns connected presenter tabs for a game.
func (h *Hub) PresenceTabs(gameID uuid.UUID) []TabPresence {
	h.mu.RLock()
	defer h.mu.RUnlock()
	r := h.rooms[gameID]
	out := []TabPresence{}
	if r == nil {
		return out
	}
	for c := range r.presenter {
		out = append(out, TabPresence{
			UserID: c.UserID, Username: c.Username, DisplayName: c.DisplayName,
			TabID: c.TabID, ConnectedAt: c.ConnectedAt,
		})
	}
	return out
}

// Locks returns a snapshot of active locks for a game.
func (h *Hub) Locks(gameID uuid.UUID) []Lock {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := []Lock{}
	if r := h.rooms[gameID]; r != nil {
		for _, l := range r.locks {
			out = append(out, *l)
		}
	}
	return out
}

type presenceMsg struct {
	Type string        `json:"type"`
	Tabs []TabPresence `json:"tabs"`
}

type locksMsg struct {
	Type  string `json:"type"`
	Locks []Lock `json:"locks"`
}

// BroadcastSnapshots sends full presence and locks snapshots to presenter tabs.
func (h *Hub) BroadcastSnapshots(gameID uuid.UUID) {
	tabs := h.PresenceTabs(gameID)
	locks := h.Locks(gameID)
	pres, _ := json.Marshal(presenceMsg{Type: "presence", Tabs: tabs})
	lm, _ := json.Marshal(locksMsg{Type: "locks", Locks: locks})
	h.mu.RLock()
	r := h.rooms[gameID]
	var targets []*Client
	if r != nil {
		for c := range r.presenter {
			targets = append(targets, c)
		}
	}
	h.mu.RUnlock()
	for _, c := range targets {
		c.TrySend(pres)
		c.TrySend(lm)
	}
}

// SendToClient marshals v and enqueues it to the client (non-blocking).
func SendToClient(c *Client, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	c.TrySend(b)
}
