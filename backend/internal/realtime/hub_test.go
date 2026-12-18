package realtime

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func recv(t *testing.T, c *Client) map[string]any {
	t.Helper()
	select {
	case b := <-c.Send():
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatalf("invalid json message %q: %v", string(b), err)
		}
		return m
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for message")
		return nil
	}
}

// recvType drains messages until one of the given type arrives.
func recvType(t *testing.T, c *Client, typ string) map[string]any {
	t.Helper()
	deadline := time.After(time.Second)
	for {
		select {
		case b := <-c.Send():
			var m map[string]any
			if err := json.Unmarshal(b, &m); err != nil {
				t.Fatalf("invalid json message %q: %v", string(b), err)
			}
			if m["type"] == typ {
				return m
			}
		case <-deadline:
			t.Fatalf("timed out waiting for message type %q", typ)
			return nil
		}
	}
}

func expectEmpty(t *testing.T, c *Client) {
	t.Helper()
	select {
	case b := <-c.Send():
		t.Fatalf("unexpected message: %s", string(b))
	case <-time.After(30 * time.Millisecond):
	}
}

func TestPublishAudienceRouting(t *testing.T) {
	h := NewHub(testLogger())
	gameID := uuid.New()
	class := NewClient(context.Background(), gameID, RoleClass, uuid.Nil, "", "", "class-tab")
	pres := NewClient(context.Background(), gameID, RolePresenter, uuid.New(), "host", "Host", "tab-1")
	h.Register(class)
	h.Register(pres)
	// Drain snapshot messages sent to presenter.
	drain(pres)

	h.PublishRaw(gameID, "public", []byte(`{"type":"event","n":1}`))
	if m := recv(t, class); m["n"] != float64(1) {
		t.Fatalf("class did not receive public event: %v", m)
	}
	if m := recv(t, pres); m["n"] != float64(1) {
		t.Fatalf("presenter did not receive public event: %v", m)
	}

	h.PublishRaw(gameID, "presenters", []byte(`{"type":"event","n":2}`))
	expectEmpty(t, class)
	if m := recv(t, pres); m["n"] != float64(2) {
		t.Fatalf("presenter did not receive presenters event: %v", m)
	}

	h.PublishRaw(gameID, "internal", []byte(`{"type":"event","n":3}`))
	expectEmpty(t, class)
	expectEmpty(t, pres)

	// Publish to another game must not leak.
	other := uuid.New()
	h.PublishRaw(other, "public", []byte(`{"type":"event","n":4}`))
	expectEmpty(t, class)
	expectEmpty(t, pres)
}

func drain(c *Client) {
	for {
		select {
		case <-c.Send():
		default:
			return
		}
	}
}

func TestLocksConflictAndRelease(t *testing.T) {
	h := NewHub(testLogger())
	gameID := uuid.New()
	userA := uuid.New()
	userB := uuid.New()
	tabA := NewClient(context.Background(), gameID, RolePresenter, userA, "alice", "Alice", "tab-a")
	tabA2 := NewClient(context.Background(), gameID, RolePresenter, userA, "alice", "Alice", "tab-a2")
	tabB := NewClient(context.Background(), gameID, RolePresenter, userB, "bob", "Bob", "tab-b")
	h.Register(tabA)
	h.Register(tabA2)
	h.Register(tabB)
	drain(tabA)
	drain(tabA2)
	drain(tabB)

	taskID, teamID := uuid.New(), uuid.New()
	ok, holder := h.AcquireLock(tabA, taskID, teamID)
	if !ok || holder != nil {
		t.Fatalf("expected first acquire to succeed, ok=%v holder=%+v", ok, holder)
	}
	// Re-acquire by same connection is idempotent.
	if ok, holder := h.AcquireLock(tabA, taskID, teamID); !ok || holder == nil || holder.TabID != "tab-a" {
		t.Fatalf("same client re-acquire failed: ok=%v holder=%+v", ok, holder)
	}
	// Different tab of the same user conflicts — tabs are separate owners.
	ok, holder = h.AcquireLock(tabA2, taskID, teamID)
	if ok || holder == nil || holder.PresenterID != userA || holder.TabID != "tab-a" {
		t.Fatalf("expected conflict with holder tab-a, ok=%v holder=%+v", ok, holder)
	}
	// Another user conflicts too.
	ok, holder = h.AcquireLock(tabB, taskID, teamID)
	if ok || holder == nil || holder.Username != "alice" {
		t.Fatalf("expected conflict for bob, ok=%v holder=%+v", ok, holder)
	}
	// Snapshot update was broadcast to all presenters.
	msg := recvType(t, tabB, "locks")
	locks := msg["locks"].([]any)
	if len(locks) != 1 {
		t.Fatalf("expected 1 lock in snapshot, got %d", len(locks))
	}
	drain(tabA)
	drain(tabA2)
	drain(tabB)

	// Non-owner release must not drop the lock.
	h.ReleaseLock(tabB, taskID, teamID)
	if len(h.Locks(gameID)) != 1 {
		t.Fatalf("non-owner release dropped lock")
	}
	// Disconnect of owning tab releases the lock.
	h.Unregister(tabA)
	if len(h.Locks(gameID)) != 0 {
		t.Fatalf("unregister did not release lock: %+v", h.Locks(gameID))
	}
	// Now another tab can acquire.
	if ok, _ := h.AcquireLock(tabA2, taskID, teamID); !ok {
		t.Fatalf("lock should be available after disconnect")
	}
}

func TestReconnectSameTabReplacesOldConnection(t *testing.T) {
	h := NewHub(testLogger())
	gameID := uuid.New()
	userID := uuid.New()
	old := NewClient(context.Background(), gameID, RolePresenter, userID, "alice", "Alice", "tab-1")
	h.Register(old)
	drain(old)
	taskID, teamID := uuid.New(), uuid.New()
	if ok, _ := h.AcquireLock(old, taskID, teamID); !ok {
		t.Fatal("acquire failed")
	}
	drain(old)

	replacement := NewClient(context.Background(), gameID, RolePresenter, userID, "alice", "Alice", "tab-1")
	h.Register(replacement)
	select {
	case <-old.Done():
	case <-time.After(time.Second):
		t.Fatal("old connection was not closed on reconnect with same tab_id")
	}
	if len(h.Locks(gameID)) != 0 {
		t.Fatalf("old connection's locks should be released, got %+v", h.Locks(gameID))
	}
	tabs := h.PresenceTabs(gameID)
	if len(tabs) != 1 || tabs[0].TabID != "tab-1" {
		t.Fatalf("unexpected presence tabs: %+v", tabs)
	}
	h.Unregister(old) // no-op, must not remove replacement
	if len(h.PresenceTabs(gameID)) != 1 {
		t.Fatalf("unregistering old client removed replacement")
	}
}

func TestCloseGameClosesAllTabsAndDropsRoom(t *testing.T) {
	h := NewHub(testLogger())
	gameID := uuid.New()
	class := NewClient(context.Background(), gameID, RoleClass, uuid.Nil, "", "", "class")
	presenter := NewClient(context.Background(), gameID, RolePresenter, uuid.New(), "host", "Host", "tab-1")
	h.Register(class)
	h.Register(presenter)
	otherGame := uuid.New()
	other := NewClient(context.Background(), otherGame, RoleClass, uuid.Nil, "", "", "class")
	h.Register(other)

	h.CloseGame(gameID)
	for _, c := range []*Client{class, presenter} {
		select {
		case <-c.Done():
		case <-time.After(time.Second):
			t.Fatal("expected game connection to be closed")
		}
	}
	select {
	case <-other.Done():
		t.Fatal("connection of another game should stay open")
	default:
	}
	if len(h.PresenceTabs(gameID)) != 0 || len(h.Locks(gameID)) != 0 {
		t.Fatalf("game room was not cleared: tabs=%v locks=%v", h.PresenceTabs(gameID), h.Locks(gameID))
	}
	h.mu.RLock()
	_, exists := h.rooms[gameID]
	h.mu.RUnlock()
	if exists {
		t.Fatal("game room still registered after CloseGame")
	}
}

func TestKickPresenterClosesAllTabs(t *testing.T) {
	h := NewHub(testLogger())
	gameID := uuid.New()
	u1, u2 := uuid.New(), uuid.New()
	c1 := NewClient(context.Background(), gameID, RolePresenter, u1, "a", "A", "t1")
	c2 := NewClient(context.Background(), gameID, RolePresenter, u1, "a", "A", "t2")
	c3 := NewClient(context.Background(), gameID, RolePresenter, u2, "b", "B", "t3")
	h.Register(c1)
	h.Register(c2)
	h.Register(c3)
	h.KickPresenter(gameID, u1)
	for _, c := range []*Client{c1, c2} {
		select {
		case <-c.Done():
		case <-time.After(time.Second):
			t.Fatal("expected kicked client to be closed")
		}
	}
	select {
	case <-c3.Done():
		t.Fatal("unrelated presenter should not be kicked")
	default:
	}
	pres := recvType(t, c3, "presence")
	// Presence is only updated on disconnect/unregister; kick closes connection
	// and the WS handler unregisters it. Presence snapshot here still lists all
	// registered clients until handlers run.
	if pres["tabs"] == nil {
		t.Fatal("expected tabs in presence message")
	}
}

func TestPresenceAndLocksSnapshots(t *testing.T) {
	h := NewHub(testLogger())
	gameID := uuid.New()
	u1 := uuid.New()
	c := NewClient(context.Background(), gameID, RolePresenter, u1, "alice", "Alice", "tab-1")
	h.Register(c)
	// Register sends presence + locks snapshots.
	pres := recvType(t, c, "presence")
	tabs := pres["tabs"].([]any)
	if len(tabs) != 1 {
		t.Fatalf("expected 1 tab, got %v", tabs)
	}
	entry := tabs[0].(map[string]any)
	if entry["tab_id"] != "tab-1" || entry["username"] != "alice" {
		t.Fatalf("unexpected tab entry: %v", entry)
	}
	locks := recvType(t, c, "locks")
	if arr, _ := locks["locks"].([]any); len(arr) != 0 {
		t.Fatalf("expected no locks, got %v", locks)
	}
}
